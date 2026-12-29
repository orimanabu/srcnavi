# srcnavi

A local web server for browsing a source tree that has been indexed by
[GNU Global](https://www.gnu.org/software/global/). It works on trees as large as the Linux kernel.

## Usage

Requires Go to build, and the `global` command at run time. Blame also needs `git`.

```
go install github.com/orimanabu/srcnavi@latest

cd ~/src/linux && gtags      # once, to create the tags
srcnavi ~/src/linux          # then open http://127.0.0.1:8080
```

With `-online`, a "Find PR" button next to each blamed commit finds its pull request on GitHub. It sends
the repository name and the commit ID, only when you press it. It uses the token in `GH_TOKEN` or
`GITHUB_TOKEN`, or the login of the `gh` command. Without any of these, only public repositories work
and GitHub allows few requests. Without `-online`, srcnavi never uses the network.

In a Linux kernel tree the button is "Find mail" instead. It opens the mail that the commit names in a
`Link:` line, or else searches lore.kernel.org for the author date, the subject and the patch ID of the
commit. Results that do not match exactly are shown as candidates. `-lore` offers this in every
repository, for other projects with archives there.

Flags: `-port` changes the port (0 picks a free one), and `-global` sets the path of `global`.

- Click a symbol to go to its definition. If there are several, choose from the list.
- Click a definition, or Shift+click any symbol, to list its references.
- With lines selected, press `b` or the Blame button to list the commits that last changed them.
  "Blame before this" follows the lines past a commit, which helps when it only changed formatting.
  If the repository has a GitHub remote, the commit ID links to the commit on GitHub.
- Press `/` to find a file or symbol. Several words narrow down a path, for example `sched core`.
- Click a line number to link to the line. Shift+click another one to select a range.

The theme follows the system unless you choose one with the button at the top right. If a file changed
after the tags were made, a warning asks you to run `global -u`, because its links can be wrong.

The server listens on 127.0.0.1 only and never writes to the source tree. It has no login, so other
users of the same machine can read the tree through it.

## License

MIT
