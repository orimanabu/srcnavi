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
	"strings"
	"syscall"

	"github.com/orimanabu/srcnavi/internal/command"
	"github.com/orimanabu/srcnavi/internal/forge"
	"github.com/orimanabu/srcnavi/internal/git"
	"github.com/orimanabu/srcnavi/internal/gtags"
	"github.com/orimanabu/srcnavi/internal/lore"
	"github.com/orimanabu/srcnavi/internal/server"
)

// maxCommands limits how many external programs run at the same time.
const maxCommands = 4

func main() {
	port := flag.Int("port", 8080, "port to listen on at 127.0.0.1; 0 picks a free one")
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
	if err := run(dir, *global, *label, *port, *online, *always, *gitlab); err != nil {
		fmt.Fprintln(os.Stderr, "srcnavi:", err)
		os.Exit(1)
	}
}

func run(dir, global, label string, port int, online, alwaysLore bool, gitlab string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runner := command.NewRunner(maxCommands)
	tags, err := gtags.Open(ctx, runner, global, dir, label)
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
	fmt.Printf("Serving %s at http://%s\n", tags.Root(), ln.Addr())
	return srv.Run(ctx, ln)
}
