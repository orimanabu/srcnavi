package lore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLinks(t *testing.T) {
	msg := `sched: Fix it

See Link: https://lore.kernel.org/r/inline@example.com for more.

Reported-by: X <x@example.com>
Link: https://lore.kernel.org/all/report@example.com/T/#u
Link: https://bugzilla.kernel.org/show_bug.cgi?id=1
Link: https://lore.kernel.org/all/
Link: https://lore.kernel.org.evil.example/r/a@b
Signed-off-by: Y <y@example.com>
link: http://lkml.kernel.org/r/20200101.a%2Bb@example.com
Link: https://patch.msgid.link/patch-1@example.com
Link: https://patch.msgid.link/patch-1@example.com
Message-ID: <trailer@example.com>
`
	var got []string
	for _, l := range Links(msg) {
		got = append(got, fmt.Sprint(l.ID, " ", l.Patch))
	}
	want := "patch-1@example.com true,trailer@example.com true,report@example.com false,20200101.a+b@example.com false"
	if s := strings.Join(got, ","); s != want {
		t.Errorf("got  %s\nwant %s", s, want)
	}
	if u := mailURL("a/b?c@d"); u != siteURL+"/all/a%2Fb%3Fc@d/" {
		t.Errorf("address %s", u)
	}
}

func atom(title, name, email, updated, id string) string {
	return fmt.Sprintf(`<entry><author><name>%s</name><email>%s</email></author><title>%s</title><updated>%s</updated><link href="https://lore.kernel.org/all/%s/"/></entry>`,
		name, email, title, updated, id)
}

// archive serves fixed answers. Queries that are not listed find nothing.
type archive struct {
	t       *testing.T
	raw     map[string]string // By path.
	results map[string]string // By the start of the query.
	asked   []string
}

func (a *archive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.UserAgent() != "srcnavi" {
		a.t.Errorf("user agent %q", r.UserAgent())
	}
	if raw, ok := a.raw[r.URL.Path]; ok {
		a.asked = append(a.asked, r.URL.Path)
		fmt.Fprint(w, raw)
		return
	}
	q := r.FormValue("q")
	a.asked = append(a.asked, q)
	for prefix, entries := range a.results {
		if q != "" && strings.HasPrefix(q, prefix) {
			fmt.Fprintf(w, `<?xml version="1.0" encoding="us-ascii"?><feed xmlns="http://www.w3.org/2005/Atom"><title>x</title>%s</feed>`, entries)
			return
		}
	}
	http.NotFound(w, r)
}

func find(t *testing.T, a *archive, message string) []Mail {
	t.Helper()
	a.t = t
	srv := httptest.NewServer(a)
	defer srv.Close()
	c := New()
	c.site = srv.URL
	got, err := c.Find(context.Background(), Commit{
		Author: "Ann", Email: "ann@example.com", Message: message,
		Authored:  time.Date(2026, 3, 1, 21, 0, 5, 0, time.FixedZone("", 9*3600)),
		Committed: time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC),
		PatchID:   func(context.Context) (string, error) { return "abc", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func show(mails []Mail) string {
	var s []string
	for _, m := range mails {
		s = append(s, fmt.Sprintf("%s %v %s", strings.TrimSuffix(strings.TrimPrefix(m.URL, siteURL+"/all/"), "/"), m.Sure, m.Why))
	}
	return strings.Join(s, "; ")
}

const day = "2026-03-01T12:00:09Z"

func TestExactTimeNeedsOneQuery(t *testing.T) {
	a := &archive{results: map[string]string{
		"dt:20260301120005..20260301120005": atom("[PATCH v2 1/3] a:\n b &#34;c&#34;", "Forwarder", "f@example.com", day, "right@x") +
			atom("Re: other", "Ann", "ann@example.com", day, "other@x"),
	}}
	if got := show(find(t, a, "a: b \"c\"\n\nbody")); got != "right@x true same subject, date" || len(a.asked) != 1 {
		t.Errorf("got %s after %q", got, a.asked)
	}
}

func TestCandidates(t *testing.T) {
	a := &archive{results: map[string]string{
		`s:"a: b"`: atom("[PATCH 6.1 10/99] a: b", "Greg", "g@example.com", "2026-04-01T00:00:00Z", "stable@x") +
			atom("Re: [PATCH] a: b", "Ann", "ann@example.com", day, "reply@x") +
			atom("[PATCH v4] a: b", "Ann", "ann@example.com", "2026-03-20T00:00:00Z", "later@x") +
			atom("[PATCH v3] a: b", "Ann", "ann@example.com", "2026-03-03T00:00:00Z", "v3@x") +
			atom("[PATCH v2] a: b", "Ann", "ann@example.com", "2026-03-02T00:00:00Z", "v2@x") +
			atom("[PATCH] a: b and more", "Ann", "ann@example.com", day, "longer@x"),
		"patchid:abc": atom("[PATCH v2] a: b", "Ann", "ann@example.com", "2026-03-02T00:00:00Z", "v2@x") +
			atom("[RFC PATCH] old title", "Bob", "b@example.com", "2026-02-01T00:00:00Z", "renamed@x"),
	}}
	want := "v2@x false same subject, content, author; v3@x false same subject, author; later@x false same subject, author; renamed@x false same content"
	if got := show(find(t, a, "a: b")); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestLinkedMail(t *testing.T) {
	raw := "From mboxrd@z Thu Jan  1 00:00:00 1970\nFrom: =?utf-8?q?J=C3=B6rg?= <j@example.com>\nSubject: [PATCH] a:\n =?utf-8?q?b?=\nDate: Sun, 1 Mar 2026 12:00:05 +0000\n\nbody\n"
	a := &archive{raw: map[string]string{"/all/p@x/raw": raw}}
	got := find(t, a, "a: b\n\nLink: https://patch.msgid.link/p@x\n")
	if len(got) != 1 || got[0] != (Mail{"[PATCH] a: b", "Jörg", "2026-03-01", siteURL + "/all/p@x/", true, "linked from the commit"}) || len(a.asked) != 1 {
		t.Errorf("got %+v after %q", got, a.asked)
	}
}

func TestLinkToAReportStillSearches(t *testing.T) {
	a := &archive{
		raw:     map[string]string{"/all/bug@x/raw": "From: B <b@example.com>\nSubject: it broke\n\n"},
		results: map[string]string{"dt:": atom("[PATCH] a: b", "Ann", "ann@example.com", day, "p@x")},
	}
	got := show(find(t, a, "a: b\n\nLink: https://lore.kernel.org/r/bug@x\nLink: https://lore.kernel.org/r/gone@x\n"))
	if want := "bug@x true linked from the commit; p@x true same subject, author, date"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestNothingFound(t *testing.T) {
	a := &archive{}
	if got := find(t, a, "a: b"); got == nil || len(got) != 0 || len(a.asked) != 3 {
		t.Errorf("got %v after %q", got, a.asked)
	}
}

func TestFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	c := New()
	c.site = srv.URL
	var e *Error
	if _, err := c.Find(context.Background(), Commit{Message: "a"}); !errors.As(err, &e) || !strings.Contains(e.Message, "503") {
		t.Errorf("got %v", err)
	}
}
