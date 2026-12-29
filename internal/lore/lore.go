// Package lore finds the mails that carried a commit in the archives at
// lore.kernel.org.
package lore

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	siteURL = "https://lore.kernel.org"
	// maxBody bounds the size of a list of search results.
	maxBody = 8 << 20
	// maxHeader bounds how much of a mail is read, since only the header is
	// of interest.
	maxHeader = 256 << 10
	// maxLinks and maxFound bound the mails taken from links and searches.
	maxLinks = 5
	maxFound = 5
	// maxRequests is the number of requests to the site at the same time.
	maxRequests = 2
)

// Error is a failure reported by the site or by the network.
type Error struct{ Message string }

func (e *Error) Error() string { return "lore.kernel.org: " + e.Message }

// Commit is what a search needs to know about a commit.
type Commit struct {
	Author    string
	Email     string
	Authored  time.Time
	Committed time.Time
	// Message is the full message, starting with the subject.
	Message string
	// PatchID returns the result of git patch-id --stable. It is called only
	// when the subject is not enough.
	PatchID func(context.Context) (string, error)
}

func (c *Commit) subject() string {
	s, _, _ := strings.Cut(c.Message, "\n")
	return s
}

// Mail is a mail in the archive.
type Mail struct {
	Subject string `json:"subject"`
	From    string `json:"from"`
	Date    string `json:"date"`
	URL     string `json:"url"`
	// Sure is set when the commit names this mail, or when author, date and
	// content agree. Other mails are only candidates.
	Sure bool `json:"sure"`
	// Why says what the mail and the commit have in common.
	Why string `json:"why"`
}

// Client asks lore.kernel.org.
type Client struct {
	// HTTP can be replaced in tests.
	HTTP  *http.Client
	site  string
	slots chan struct{}
}

// New returns a client for lore.kernel.org.
func New() *Client {
	return &Client{
		HTTP:  &http.Client{Timeout: 25 * time.Second},
		site:  siteURL,
		slots: make(chan struct{}, maxRequests),
	}
}

// Find returns the mails for a commit, the best first. Mails that the commit
// message links to come first. A search follows only if none of them is the
// patch itself, because a link can also point to a bug report.
func (c *Client) Find(ctx context.Context, commit Commit) ([]Mail, error) {
	mails := []Mail{}
	havePatch := false
	for _, l := range Links(commit.Message) {
		m, err := c.mail(ctx, l.ID)
		if err != nil {
			return nil, err
		}
		if m == nil {
			continue
		}
		m.Sure = true
		m.Why = "linked from the commit"
		if l.Patch || sameSubject(m.Subject, commit.subject()) {
			havePatch = true
		}
		mails = append(mails, *m)
	}
	if havePatch {
		return mails, nil
	}
	found, err := c.search(ctx, commit)
	if err != nil {
		return nil, err
	}
	for _, m := range found {
		// The search repeats what a link already gave.
		if !slices.ContainsFunc(mails, func(o Mail) bool { return o.URL == m.URL }) {
			mails = append(mails, m)
		}
	}
	return mails, nil
}

// Link is a Message-ID found in a commit message.
type Link struct {
	ID string
	// Patch is set when the address is one that is only used for patches.
	Patch bool
}

var (
	trailerRE = regexp.MustCompile(`(?mi)^[ \t]*(?:link|message-id):[ \t]*(\S+)`)
	idRE      = regexp.MustCompile(`^[^\s<>/\x00-\x1f]+@[^\s<>/\x00-\x1f]+$`)
)

// Links returns the mails that a commit message names in its trailers.
func Links(message string) []Link {
	var links []Link
	for _, m := range trailerRE.FindAllStringSubmatch(message, -1) {
		l, ok := parseLink(m[1])
		if ok && len(links) < maxLinks && !slices.ContainsFunc(links, func(o Link) bool { return o.ID == l.ID }) {
			links = append(links, l)
		}
	}
	// Links made for patches first.
	slices.SortStableFunc(links, func(a, b Link) int {
		switch {
		case a.Patch == b.Patch:
			return 0
		case a.Patch:
			return -1
		}
		return 1
	})
	return links
}

func parseLink(s string) (Link, bool) {
	if id := strings.Trim(s, "<>"); idRE.MatchString(id) && !strings.Contains(id, ":") {
		return Link{ID: id, Patch: true}, true // A Message-ID trailer.
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return Link{}, false
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	var id string
	patch := false
	switch strings.ToLower(u.Hostname()) {
	case "patch.msgid.link":
		id, patch = parts[0], true
	case "msgid.link":
		id = parts[0]
	case "lore.kernel.org", "lkml.kernel.org":
		// The first part is the name of a list, "all" or "r".
		if len(parts) < 2 {
			return Link{}, false
		}
		id = parts[1]
	default:
		return Link{}, false
	}
	id, err = url.PathUnescape(id)
	if err != nil || !idRE.MatchString(id) {
		return Link{}, false
	}
	return Link{ID: id, Patch: patch}, true
}

func mailURL(id string) string { return siteURL + "/all/" + url.PathEscape(id) + "/" }

// errNotFound stands for the status 404, which is also the answer to a search
// without results.
var errNotFound = errors.New("not found")

func (c *Client) get(ctx context.Context, path string, limit int64) ([]byte, error) {
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.site+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "srcnavi")
	res, err := c.HTTP.Do(req)
	var body []byte
	if err == nil {
		defer res.Body.Close()
		switch res.StatusCode {
		case http.StatusOK:
			body, err = io.ReadAll(io.LimitReader(res.Body, limit))
		case http.StatusNotFound:
			return nil, errNotFound
		default:
			return nil, &Error{res.Status}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, &Error{err.Error()}
	}
	return body, nil
}

// mail reads the header of one mail. It returns nil if the archive does not
// have it.
func (c *Client) mail(ctx context.Context, id string) (*Mail, error) {
	raw, err := c.get(ctx, "/all/"+url.PathEscape(id)+"/raw", maxHeader)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The answer is a mailbox, which starts with a "From " line.
	if bytes.HasPrefix(raw, []byte("From ")) {
		_, raw, _ = bytes.Cut(raw, []byte("\n"))
	}
	m := &Mail{Subject: id, URL: mailURL(id)}
	msg, err := mail.ReadMessage(bufio.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return m, nil // The link still works.
	}
	m.Subject = decode(msg.Header.Get("Subject"))
	if from, err := mail.ParseAddress(msg.Header.Get("From")); err == nil {
		m.From = cmp.Or(from.Name, from.Address)
	} else {
		m.From = decode(msg.Header.Get("From"))
	}
	if date, err := msg.Header.Date(); err == nil {
		m.Date = date.Format(time.DateOnly)
	}
	return m, nil
}

func decode(s string) string {
	if d, err := new(mime.WordDecoder).DecodeHeader(s); err == nil {
		s = d
	}
	return strings.ToValidUTF8(strings.Join(strings.Fields(s), " "), "\uFFFD")
}

// entry is one search result.
type entry struct {
	Title  string `xml:"title"`
	Author struct {
		Name  string `xml:"name"`
		Email string `xml:"email"`
	} `xml:"author"`
	// Updated is the time of receipt, not the Date header.
	Updated time.Time `xml:"updated"`
	Link    struct {
		Href string `xml:"href,attr"`
	} `xml:"link"`
}

func (c *Client) query(ctx context.Context, q string) ([]entry, error) {
	body, err := c.get(ctx, "/all/?"+url.Values{"q": {q}, "x": {"A"}}.Encode(), maxBody)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var feed struct {
		Entries []entry `xml:"entry"`
	}
	d := xml.NewDecoder(bytes.NewReader(body))
	// The site declares US-ASCII, which is also valid UTF-8.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	if err := d.Decode(&feed); err != nil {
		return nil, &Error{"unexpected answer: " + err.Error()}
	}
	return feed.Entries, nil
}

// search looks for the time first. git am takes the author date of a commit
// from the Date header of the mail, so that one query mostly finds the mail.
// The subject and the content help when the author date is another one.
func (c *Client) search(ctx context.Context, commit Commit) ([]Mail, error) {
	r := ranking{commit: commit, found: map[string]*candidate{}}
	at := commit.Authored.UTC().Format("20060102150405")
	entries, err := c.query(ctx, "dt:"+at+".."+at)
	if err != nil {
		return nil, err
	}
	r.add(entries, func(c *candidate) { c.date = true })
	if r.sure() {
		return r.best(), nil
	}
	// Quotes would end the phrase.
	if s := strings.TrimSpace(strings.ReplaceAll(commit.subject(), `"`, " ")); s != "" {
		if entries, err = c.query(ctx, `s:"`+s+`"`); err != nil {
			return nil, err
		}
		r.add(entries, nil)
	}
	id, err := commit.PatchID(ctx)
	if err != nil {
		return nil, err
	}
	if id != "" {
		if entries, err = c.query(ctx, "patchid:"+id); err != nil {
			return nil, err
		}
		r.add(entries, func(c *candidate) { c.content = true })
	}
	return r.best(), nil
}

// candidate is a mail with what it has in common with the commit.
type candidate struct {
	entry
	subject, content, author, date bool
}

// sure does not ask for the author, because a mail can carry the patch of
// somebody else.
func (c *candidate) sure() bool { return c.date && (c.subject || c.content) }

// plausible drops mails that share too little, replies, and reposts for stable
// kernels.
func (c *candidate) plausible() bool {
	if c.sure() {
		return true
	}
	prefix := prefixRE.FindString(c.Title)
	return patchRE.MatchString(prefix) && !stableRE.MatchString(prefix) &&
		(c.subject || c.content || c.date && c.author)
}

func (c *candidate) score() int {
	n := 0
	for _, x := range []struct {
		ok     bool
		weight int
	}{{c.date, 8}, {c.author, 4}, {c.content, 2}, {c.subject, 1}} {
		if x.ok {
			n += x.weight
		}
	}
	return n
}

func (c *candidate) why() string {
	var s []string
	for _, x := range []struct {
		ok   bool
		name string
	}{{c.subject, "subject"}, {c.content, "content"}, {c.author, "author"}, {c.date, "date"}} {
		if x.ok {
			s = append(s, x.name)
		}
	}
	return "same " + strings.Join(s, ", ")
}

type ranking struct {
	commit Commit
	found  map[string]*candidate
}

var (
	prefixRE = regexp.MustCompile(`^\s*(?:\[[^\]]*\]\s*)+`)
	patchRE  = regexp.MustCompile(`(?i)\b(?:patch|rfc)`)
	// Reposts for stable kernels have a version in the prefix, such as
	// "[PATCH 6.1 109/540]".
	stableRE = regexp.MustCompile(`(?i)\bstable\b|\bautosel\b|\b\d+\.\d+`)
)

func normalize(subject string) string {
	return strings.ToLower(strings.Join(strings.Fields(prefixRE.ReplaceAllString(subject, "")), " "))
}

func sameSubject(mail, commit string) bool { return normalize(mail) == normalize(commit) }

// add records search results. The function mark notes what the search proves.
func (r *ranking) add(entries []entry, mark func(*candidate)) {
	for _, e := range entries {
		if !strings.HasPrefix(e.Link.Href, siteURL+"/") {
			continue // Never pass on a link to another site.
		}
		c := r.found[e.Link.Href]
		if c == nil {
			e.Title = decodeTitle(e.Title)
			c = &candidate{entry: e, subject: sameSubject(e.Title, r.commit.subject())}
			c.author = strings.EqualFold(e.Author.Email, r.commit.Email) || strings.EqualFold(e.Author.Name, r.commit.Author)
			r.found[e.Link.Href] = c
		}
		if mark != nil {
			mark(c)
		}
	}
}

func decodeTitle(s string) string { return strings.Join(strings.Fields(html.UnescapeString(s)), " ") }

func (r *ranking) sure() bool {
	for _, c := range r.found {
		if c.sure() {
			return true
		}
	}
	return false
}

func (r *ranking) best() []Mail {
	var list []*candidate
	sure := r.sure()
	for _, c := range r.found {
		if c.plausible() && (c.sure() || !sure) {
			list = append(list, c)
		}
	}
	// Among equal mails, the one that was applied is most likely the last
	// version sent before the commit was made.
	late := func(c *candidate) bool { return c.Updated.After(r.commit.Committed) }
	slices.SortFunc(list, func(a, b *candidate) int {
		if n := b.score() - a.score(); n != 0 {
			return n
		}
		if late(a) != late(b) {
			if late(b) {
				return -1
			}
			return 1
		}
		return cmp.Or(b.Updated.Compare(a.Updated), strings.Compare(a.Link.Href, b.Link.Href))
	})
	var mails []Mail
	for _, c := range list[:min(len(list), maxFound)] {
		mails = append(mails, Mail{
			Subject: c.Title, From: cmp.Or(c.Author.Name, c.Author.Email), Date: c.Updated.Format(time.DateOnly),
			URL: c.Link.Href, Sure: c.sure(), Why: c.why(),
		})
	}
	return mails
}

// String helps in error messages of tests.
func (m Mail) String() string { return fmt.Sprintf("%s (%s) %s", m.Subject, m.Why, m.URL) }
