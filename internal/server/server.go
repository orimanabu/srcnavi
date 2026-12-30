// Package server provides the web interface.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/orimanabu/srcnavi/internal/forge"
	"github.com/orimanabu/srcnavi/internal/git"
	"github.com/orimanabu/srcnavi/internal/gtags"
	"github.com/orimanabu/srcnavi/internal/lore"
	"github.com/orimanabu/srcnavi/internal/source"
)

const (
	pageSize      = 200
	maxSuggest    = 30
	maxChunk      = 1000
	cacheBytes    = 128 << 20
	largeFileSize = 2 << 20
)

//go:embed web
var web embed.FS

// Server serves one source tree.
type Server struct {
	tags   *gtags.Client
	git    *git.Client
	net    *Online // Nil unless the user allowed network access.
	gitlab []string
	tree   *source.Tree
	cache  *cache
	large  int64
}

// Online has the clients that use the network.
type Online struct {
	Forge *forge.Client
	Lore  *lore.Client
	// AlwaysLore looks for mails in every repository, not only in the kernel.
	AlwaysLore bool
}

// New returns a server for the tree that tags covers. When online is nil it
// never uses the network.
// The hosts in gitlab are GitLab servers whose name does not show it.
func New(tags *gtags.Client, history *git.Client, online *Online, gitlab []string) (*Server, error) {
	tree, err := source.OpenTree(tags.Root())
	if err != nil {
		return nil, err
	}
	return &Server{tags: tags, git: history, net: online, gitlab: gitlab, tree: tree, cache: newCache(cacheBytes), large: largeFileSize}, nil
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	assets, err := fs.Sub(web, "web")
	if err != nil {
		panic(err)
	}
	page := func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, assets, "app.html")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", page)
	mux.HandleFunc("GET /src/", page)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(assets)))
	mux.HandleFunc("GET /api/info", api(s.info))
	mux.HandleFunc("GET /api/tree", api(s.list))
	mux.HandleFunc("GET /api/file", api(s.file))
	mux.HandleFunc("GET /api/lines", api(s.lines))
	mux.HandleFunc("GET /api/def", api(s.find(gtags.Definition)))
	mux.HandleFunc("GET /api/ref", api(s.find(gtags.Reference)))
	mux.HandleFunc("GET /api/sym", api(s.find(gtags.Symbol)))
	mux.HandleFunc("GET /api/complete", api(s.complete))
	mux.HandleFunc("GET /api/files", api(s.files))
	mux.HandleFunc("GET /api/blame", api(s.blame))
	mux.HandleFunc("GET /api/blame/before", api(s.blameBefore))
	mux.HandleFunc("GET /api/commit", api(s.commit))
	if s.net != nil {
		// These send data to other sites, so they are POST requests: other
		// pages in the browser must not be able to trigger them.
		same := http.NewCrossOriginProtection()
		mux.Handle("POST /api/pulls", same.Handler(api(s.pulls)))
		mux.Handle("POST /api/mails", same.Handler(api(s.mails)))
	}
	return protect(mux)
}

// protect rejects requests for other hosts, which stops DNS rebinding, and
// sets headers that limit what a page can do.
func protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

func localHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return host == "localhost" || host == "127.0.0.1"
}

// api adapts a function that returns a JSON value or an error.
func api(fn func(r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		if r.Context().Err() != nil {
			return // The browser is no longer waiting.
		}
		status := http.StatusOK
		if err != nil {
			status = statusOf(err)
			msg := err.Error()
			if status == http.StatusInternalServerError {
				log.Printf("%s: %v", r.URL, err)
			}
			v = map[string]string{"error": msg}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		enc := json.NewEncoder(w)
		// The nosniff header makes escaping unnecessary, and it would make
		// the HTML in responses several times larger.
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil && r.Context().Err() == nil {
			log.Printf("%s: %v", r.URL, err)
		}
	}
}

var errBadRequest = errors.New("bad request")

func statusOf(err error) int {
	var gitErr *git.Error
	var hubErr *forge.Error
	var loreErr *lore.Error
	switch {
	case errors.As(err, &hubErr), errors.As(err, &loreErr):
		return http.StatusBadGateway
	case errors.As(err, &gitErr):
		return http.StatusUnprocessableEntity
	case errors.Is(err, fs.ErrNotExist):
		return http.StatusNotFound
	case errors.Is(err, fs.ErrPermission):
		return http.StatusForbidden
	case errors.Is(err, errBadRequest), errors.Is(err, gtags.ErrBadName), errors.Is(err, gtags.ErrBadCursor),
		errors.Is(err, git.ErrBadRange), errors.Is(err, git.ErrBadCommit), errors.Is(err, forge.ErrBadCommit),
		errors.Is(err, source.ErrBadPath), errors.Is(err, source.ErrNotFile):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func (s *Server) info(*http.Request) (any, error) {
	return map[string]string{"root": s.tags.Root(), "name": filepath.Base(s.tags.Root())}, nil
}

func (s *Server) list(r *http.Request) (any, error) {
	dir := r.FormValue("dir")
	if dir == "" {
		dir = "."
	}
	return s.tree.List(dir)
}

// fileView is the answer for one file. A large file has no HTML here; the
// browser asks for its lines in parts.
type fileView struct {
	Path   string `json:"path"`
	Lines  int    `json:"lines"`
	HTML   string `json:"html"`
	Large  bool   `json:"large,omitempty"`
	Binary bool   `json:"binary,omitempty"`
	Tagged bool   `json:"tagged,omitempty"`
	// Stale means that the file changed after the tags were made.
	Stale bool `json:"stale,omitempty"`
	// NoNames means that the file is in the tags, but global finds no names
	// in it.
	NoNames bool `json:"noNames,omitempty"`
	// Label is the configuration label of GNU Global in use, if any.
	Label string `json:"label,omitempty"`
}

type fileKey struct {
	kind  string
	path  string
	mtime time.Time
	size  int64
	tags  time.Time
}

func (s *Server) file(r *http.Request) (any, error) {
	name := r.FormValue("path")
	f, st, err := s.tree.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	version := s.tags.Version()
	// Compare whole seconds, as "global -u" does. Otherwise the warning could
	// stay after an update.
	view := &fileView{Path: name, Label: s.tags.Label(), Stale: st.ModTime().Unix() > version.Unix()}
	if view.Binary, err = source.IsBinary(f); err != nil || view.Binary {
		return view, err
	}
	if st.Size() > s.large {
		x, err := s.index(name, f, st)
		if err != nil {
			return nil, err
		}
		view.Large, view.Lines, view.Tagged = true, x.Lines, true
		return view, nil
	}
	key := fileKey{"html", name, st.ModTime(), st.Size(), version}
	if v, ok := s.cache.get(key); ok {
		return v, nil
	}
	text, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	tags, err := s.tags.File(r.Context(), name)
	if err != nil {
		if r.Context().Err() != nil {
			return nil, err
		}
		// The source is still useful without links.
		log.Printf("tags of %s: %v", name, err)
	}
	lines := source.SplitLines(text)
	view.Lines, view.Tagged = len(lines), tags != nil
	view.NoNames = tags != nil && tags.Empty() && len(lines) > 0
	view.HTML = source.Render(name, lines, tags)
	if err == nil {
		s.cache.add(key, view, len(view.HTML)+256)
	}
	return view, nil
}

func (s *Server) index(name string, f io.ReadSeeker, st fs.FileInfo) (*source.LineIndex, error) {
	key := fileKey{kind: "index", path: name, mtime: st.ModTime(), size: st.Size()}
	if v, ok := s.cache.get(key); ok {
		return v.(*source.LineIndex), nil
	}
	x, err := source.NewLineIndex(f)
	if err == nil {
		s.cache.add(key, x, x.Size())
	}
	return x, err
}

func (s *Server) lines(r *http.Request) (any, error) {
	from, err1 := strconv.Atoi(r.FormValue("from"))
	count, err2 := strconv.Atoi(r.FormValue("count"))
	if err1 != nil || err2 != nil || from < 1 || count < 1 || count > maxChunk {
		return nil, errBadRequest
	}
	name := r.FormValue("path")
	f, st, err := s.tree.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	x, err := s.index(name, f, st)
	if err != nil {
		return nil, err
	}
	lines, err := x.Read(f, from, count)
	if err != nil {
		return nil, err
	}
	return map[string]string{"html": source.RenderPlain(lines, from)}, nil
}

func (s *Server) find(kind gtags.Kind) func(*http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		q := gtags.Query{
			Kind: kind, Name: r.FormValue("name"), File: r.FormValue("file"),
			Dir: r.FormValue("dir"), Cursor: r.FormValue("cursor"), Limit: pageSize,
		}
		if q.File != "" && !fs.ValidPath(q.File) {
			return nil, source.ErrBadPath
		}
		if q.Dir != "" && !s.tree.IsDir(q.Dir) {
			return nil, errors.Join(errBadRequest, errors.New("no such directory: "+q.Dir))
		}
		if q.Dir == "." {
			q.Dir = ""
		}
		return s.tags.Find(r.Context(), q)
	}
}

func (s *Server) complete(r *http.Request) (any, error) {
	return s.tags.Complete(r.Context(), r.FormValue("prefix"), maxSuggest)
}

func (s *Server) files(r *http.Request) (any, error) {
	return s.tags.FindPaths(r.Context(), r.FormValue("q"), maxSuggest)
}

// lineRange reads the parameters from and to.
func lineRange(r *http.Request) (from, to int, err error) {
	from, err1 := strconv.Atoi(r.FormValue("from"))
	to, err2 := strconv.Atoi(r.FormValue("to"))
	if err1 != nil || err2 != nil {
		return 0, 0, errBadRequest
	}
	return from, to, nil
}

// checkFile makes sure that a path names a file inside the tree before git
// gets to see it.
func (s *Server) checkFile(name string) error {
	f, _, err := s.tree.Open(name)
	if err != nil {
		return err
	}
	return f.Close()
}

// blameView adds to a blame what the browser needs to offer links.
type blameView struct {
	*git.Blame
	// Web is the address of a commit on the web when its ID is appended.
	Web string `json:"web,omitempty"`
	// Lookup is what can be looked up for a commit: "pulls", "merges", "mails"
	// or, when srcnavi is offline, nothing.
	Lookup string `json:"lookup,omitempty"`
}

func (s *Server) withForge(r *http.Request, file string, b *git.Blame, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	remotes, err := s.git.Remotes(r.Context(), file)
	if err != nil {
		return nil, err
	}
	view := blameView{Blame: b}
	repos := s.repos(remotes)
	if len(repos) > 0 {
		view.Web = repos[0].CommitURL()
	}
	switch {
	case s.net == nil:
	case s.net.AlwaysLore || s.isKernel(r.Context(), file, remotes):
		view.Lookup = "mails"
	case len(repos) > 0 && repos[0].Kind == forge.GitLab:
		view.Lookup = "merges"
	case len(repos) > 0:
		view.Lookup = "pulls"
	}
	return view, nil
}

// maxRepos limits how many repositories one lookup asks about.
const maxRepos = 3

// kernelRoot is the first commit of the Linux kernel in git. Every full clone
// of a kernel tree has it.
const kernelRoot = "1da177e4c3f41524e886b7f1b8a0c1fc7321cac2"

// kernelRemote recognizes shallow clones, which lack the first commit.
var kernelRemote = regexp.MustCompile(`(?:\bgit\.kernel\.org[:/].*/linux[^/]*|\bgithub\.com[:/]torvalds/linux(?:\.git)?)/?$`)

// isKernel reports whether a file belongs to the Linux kernel, where patches
// are sent by mail and not as pull requests.
func (s *Server) isKernel(ctx context.Context, file string, remotes []string) bool {
	return slices.ContainsFunc(remotes, kernelRemote.MatchString) || s.git.HasCommit(ctx, file, kernelRoot)
}

// repos returns the repositories on GitHub and GitLab among remotes.
func (s *Server) repos(remotes []string) []forge.Repo {
	var repos []forge.Repo
	for _, remote := range remotes {
		if repo, ok := forge.ParseRemote(remote, s.gitlab); ok && !slices.Contains(repos, repo) && len(repos) < maxRepos {
			repos = append(repos, repo)
		}
	}
	return repos
}

type pullKey struct {
	repo forge.Repo
	id   string
}

type pullsView struct {
	Pulls []forge.Pull `json:"pulls"`
	// Repos lists the repositories that were asked.
	Repos []string `json:"repos"`
}

// pulls asks each repository in turn until one knows a pull request.
func (s *Server) pulls(r *http.Request) (any, error) {
	name, id := r.FormValue("file"), r.FormValue("id")
	if err := s.checkFile(name); err != nil {
		return nil, err
	}
	remotes, err := s.git.Remotes(r.Context(), name)
	if err != nil {
		return nil, err
	}
	repos := s.repos(remotes)
	view := pullsView{Pulls: []forge.Pull{}, Repos: []string{}}
	var failed error
	for _, repo := range repos {
		view.Repos = append(view.Repos, repo.Host+"/"+repo.Path)
		key := pullKey{repo, id}
		if v, ok := s.cache.get(key); ok {
			view.Pulls = v.([]forge.Pull)
			return view, nil
		}
		found, err := s.net.Forge.Pulls(r.Context(), repo, id)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		if len(found) > 0 {
			// A merge is final. Anything else can still change.
			if found[0].State == "merged" {
				s.cache.add(key, found, 1024*len(found))
			}
			view.Pulls = found
			return view, nil
		}
	}
	if p, ok := s.pullFromMerge(r.Context(), name, id, repos); ok {
		view.Pulls, failed = []forge.Pull{p}, nil
	}
	return view, failed
}

// pullFromMerge looks into the local history when the servers know nothing.
func (s *Server) pullFromMerge(ctx context.Context, file, id string, repos []forge.Repo) (forge.Pull, bool) {
	i := slices.IndexFunc(repos, func(r forge.Repo) bool { return r.Kind == forge.GitLab })
	if i < 0 {
		return forge.Pull{}, false
	}
	merge, err := s.git.MergeOf(ctx, file, id)
	if err != nil || merge == nil {
		return forge.Pull{}, false
	}
	return forge.FromMerge(repos[i], merge.Message, merge.Committed)
}

type mailKey struct{ id string }

// mails finds the mails that carried a commit.
func (s *Server) mails(r *http.Request) (any, error) {
	name, id := r.FormValue("file"), r.FormValue("id")
	if err := s.checkFile(name); err != nil {
		return nil, err
	}
	if v, ok := s.cache.get(mailKey{id}); ok {
		return v, nil
	}
	d, err := s.git.Details(r.Context(), name, id)
	if err != nil {
		return nil, err
	}
	found, err := s.net.Lore.Find(r.Context(), lore.Commit{
		Author: d.Author, Email: d.Email, Authored: d.Authored, Committed: d.Committed, Message: d.Message,
		PatchID: func(ctx context.Context) (string, error) { return s.git.PatchID(ctx, name, id) },
	})
	if err != nil {
		return nil, err
	}
	view := map[string][]lore.Mail{"mails": found}
	if len(found) > 0 {
		s.cache.add(mailKey{id}, view, 1024*len(found))
	}
	return view, nil
}

func (s *Server) blame(r *http.Request) (any, error) {
	from, to, err := lineRange(r)
	if err != nil {
		return nil, err
	}
	name := r.FormValue("path")
	if err := s.checkFile(name); err != nil {
		return nil, err
	}
	b, err := s.git.File(r.Context(), name, from, to)
	return s.withForge(r, name, b, err)
}

func (s *Server) blameBefore(r *http.Request) (any, error) {
	from, to, err := lineRange(r)
	if err != nil {
		return nil, err
	}
	name := r.FormValue("file")
	if err := s.checkFile(name); err != nil {
		return nil, err
	}
	b, err := s.git.Before(r.Context(), name, git.Origin{
		Commit: r.FormValue("commit"), Path: r.FormValue("path"), From: from, To: to,
		Parent: r.FormValue("parent"), ParentPath: r.FormValue("parentPath"),
	})
	return s.withForge(r, name, b, err)
}

func (s *Server) commit(r *http.Request) (any, error) {
	name := r.FormValue("file")
	if err := s.checkFile(name); err != nil {
		return nil, err
	}
	msg, err := s.git.Message(r.Context(), name, r.FormValue("id"))
	if err != nil {
		return nil, err
	}
	return map[string]string{"message": msg}, nil
}

// Run serves on ln until ctx is cancelled.
func (s *Server) Run(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(stop)
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	return err
}
