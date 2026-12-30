// Command srcnavi is a local web server for browsing a source tree that has
// been indexed by GNU Global or Universal Ctags.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/orimanabu/srcnavi/internal/command"
	"github.com/orimanabu/srcnavi/internal/ctags"
	"github.com/orimanabu/srcnavi/internal/forge"
	"github.com/orimanabu/srcnavi/internal/git"
	"github.com/orimanabu/srcnavi/internal/gtags"
	"github.com/orimanabu/srcnavi/internal/lore"
	"github.com/orimanabu/srcnavi/internal/server"
	"github.com/orimanabu/srcnavi/internal/tagger"
)

// maxCommands limits how many external programs run at the same time.
const maxCommands = 4

func main() {
	port := flag.Int("port", 8080, "port to listen on at 127.0.0.1; 0 picks a free one")
	tool := flag.String("tagger", "", "tool that made the tags: global or ctags (default global if it has tags for the directory, or else ctags)")
	global := flag.String("global", "global", "path of the GNU Global command")
	label := flag.String("gtagslabel", "", "configuration label that gtags ran with, such as pygments (default $GTAGSLABEL)")
	online := flag.Bool("online", false, "allow looking up commits on GitHub, GitLab and lore.kernel.org when asked to")
	always := flag.Bool("lore", false, "with -online, look for mails in every repository, not only in the Linux kernel")
	gitlab := flag.String("gitlab", "", "comma-separated GitLab servers whose names do not start with \"gitlab\"")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: srcnavi [flags] [directory]\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	dir := "."
	switch flag.NArg() {
	case 0:
	case 1:
		dir = flag.Arg(0)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err := run(dir, *tool, *global, *label, *port, *online, *always, *gitlab); err != nil {
		fmt.Fprintln(os.Stderr, "srcnavi:", err)
		os.Exit(1)
	}
}

// openTags finds the tags for dir. The label only makes sense for GNU Global.
func openTags(ctx context.Context, runner *command.Runner, dir, tool, global, label string) (tagger.Backend, error) {
	if tool == "" && label != "" {
		tool = "global"
	}
	// Each Open returns a pointer, which must not become a non-nil interface
	// when it is nil.
	withGlobal := func() (tagger.Backend, error) {
		c, err := gtags.Open(ctx, runner, global, dir, label)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	withCtags := func() (tagger.Backend, error) {
		c, err := ctags.Open(dir)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	switch tool {
	case "global":
		return withGlobal()
	case "ctags":
		if label != "" {
			return nil, errors.New("-gtagslabel does not work with -tagger ctags")
		}
		return withCtags()
	case "":
		tags, err := withGlobal()
		if !errors.Is(err, tagger.ErrNoTags) && !errors.Is(err, exec.ErrNotFound) {
			return tags, err
		}
		tags, err2 := withCtags()
		if err2 != nil {
			return nil, errors.Join(err, err2)
		}
		return tags, nil
	}
	return nil, fmt.Errorf("unknown tagger %q: use global or ctags", tool)
}

func run(dir, tool, global, label string, port int, online, alwaysLore bool, gitlab string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runner := command.NewRunner(maxCommands)
	tags, err := openTags(ctx, runner, dir, tool, global, label)
	if err != nil {
		return err
	}
	var network *server.Online
	if online {
		network = &server.Online{
			Forge: forge.New(forge.TokenSource(runner)), Lore: lore.New(), AlwaysLore: alwaysLore,
		}
	}
	srv, err := server.New(tags, git.New(runner, tags.Root()), network, strings.Fields(strings.ToLower(strings.ReplaceAll(gitlab, ",", " "))))
	if err != nil {
		return err
	}
	// Only the local machine may connect.
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	fmt.Printf("Serving %s at http://%s with tags from %s\n", tags.Root(), ln.Addr(), tags.Traits().Name)
	return srv.Run(ctx, ln)
}
