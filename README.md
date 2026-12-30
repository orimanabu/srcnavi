# srcnavi

A local web server for browsing a source tree that has been indexed by
[GNU Global](https://www.gnu.org/software/global/) or [Universal Ctags](https://ctags.io/). It works on
trees as large as the Linux kernel.

## Usage

Requires Go to build, and the `global` command at run time unless you use ctags. Blame also needs `git`.

```
go install github.com/orimanabu/srcnavi@latest

cd ~/src/linux && gtags      # once, to create the tags
srcnavi ~/src/linux          # then open http://127.0.0.1:8080
```

`-port` changes the port (0 picks a free one), and `-global` sets the path of `global`.

### Tags from ctags

srcnavi also reads the `tags` file that Universal Ctags makes, here or in a directory above. It uses this
file when GNU Global has no tags for the directory, or with `-tagger ctags`.

```
cd ~/src/project && ctags -R --fields=+n
srcnavi -tagger ctags ~/src/project
```

ctags only records definitions, so there are no lists of references. A word becomes a link when
something with the same name is defined anywhere in the tree, so some links lead to unrelated definitions.
The file must be sorted, which is the default. `--fields=+n` adds line numbers. Without them, ctags merges
definitions of one name whose lines have the same text, and srcnavi can miss or confuse about 1% of them.

### GitHub, GitLab and mailing lists

With `-online`, a "Find PR" button next to each blamed commit finds its pull request on GitHub. It sends
the repository name and the commit ID, only when you press it. It uses the token in `GH_TOKEN` or
`GITHUB_TOKEN`, or the login of the `gh` command. Without any of these, only public repositories work
and GitHub allows few requests. Without `-online`, srcnavi never uses the network.

For repositories on GitLab the button is "Find MR". It also finds the merge requests of the project that a
fork was made from. If the server does not know the commit, srcnavi looks for a link in the merge commit
that brought it in. For private projects, put a token with the scope `read_api` in `GITLAB_TOKEN`, and
the name of the server in `GITLAB_HOST` unless it is gitlab.com. Servers whose names do not start with
"gitlab" must be listed, for example `-gitlab salsa.debian.org,invent.kde.org`.

In a Linux kernel tree the button is "Find mail" instead. It opens the mail that the commit names in a
`Link:` line, or else searches lore.kernel.org for the author date, the subject and the patch ID of the
commit. Results that do not match exactly are shown as candidates. `-lore` offers this in every
repository, for other projects with archives there.

### Other languages with GNU Global

For languages that GNU Global does not read itself, such as Rust, give srcnavi the same label as `gtags`.
Otherwise files in these languages have no links. `global -u` needs the label as well.

```
gtags --gtagslabel=pygments
srcnavi -gtagslabel pygments
global -u --gtagslabel=pygments      # after changes
```

`GTAGSLABEL=pygments` in the environment works for all three.

### In the browser

- Click a symbol to go to its definition. If there are several, choose from the list.
- Click a definition, or Shift+click any symbol, to list its references. With ctags, this lists the
  definitions of the name.
- With lines selected, press `b` or the Blame button to list the commits that last changed them.
  "Blame before this" follows the lines past a commit, which helps when it only changed formatting.
  If the repository has a remote on GitHub or GitLab, the commit ID links to its page there.
- Press `/` to find a file or symbol. Several words narrow down a path, for example `sched core`.
- Click a line number to link to the line. Shift+click another one to select a range.

The theme follows the system unless you choose one with the button at the top right. If a file changed
after the tags were made, a warning asks you to update them, because its links can be wrong.

The server listens on 127.0.0.1 only and never writes to the source tree. It has no login, so other
users of the same machine can read the tree through it.

## Development

`go test ./...` runs all tests. The tests of the web interface need Chrome or Chromium, `gtags` and
`git`, and are skipped if one is missing. `SRCNAVI_CHROME` sets the path of the browser, and
`SRCNAVI_BROWSER_TEST=required` makes a missing program an error. `go test -short ./...` leaves these
tests out.

## License

MIT
