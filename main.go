// Command srcnavi is a local web server for browsing a source tree that has
// been indexed by GNU Global.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/orimanabu/srcnavi/internal/command"
	"github.com/orimanabu/srcnavi/internal/forge"
	"github.com/orimanabu/srcnavi/internal/git"
	"github.com/orimanabu/srcnavi/internal/gtags"
	"github.com/orimanabu/srcnavi/internal/server"
)

// maxCommands limits how many external programs run at the same time.
const maxCommands = 4

func main() {
	port := flag.Int("port", 8080, "port to listen on at 127.0.0.1; 0 picks a free one")
	global := flag.String("global", "global", "path of the GNU Global command")
	online := flag.Bool("online", false, "allow looking up pull requests on GitHub when asked to")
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
	if err := run(dir, *global, *port, *online); err != nil {
		fmt.Fprintln(os.Stderr, "srcnavi:", err)
		os.Exit(1)
	}
}

func run(dir, global string, port int, online bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runner := command.NewRunner(maxCommands)
	tags, err := gtags.Open(ctx, runner, global, dir)
	if err != nil {
		return err
	}
	var hub *forge.GitHub
	if online {
		hub = forge.NewGitHub(forge.TokenSource(runner))
	}
	srv, err := server.New(tags, git.New(runner, tags.Root()), hub)
	if err != nil {
		return err
	}
	// Only the local machine may connect.
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	fmt.Printf("Serving %s at http://%s\n", tags.Root(), ln.Addr())
	return srv.Run(ctx, ln)
}
