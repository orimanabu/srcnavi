# AGENTS.md

Guidance for coding agents working in this repository.

## Project

`srcnavi` is a local web server for browsing a source tree that has been indexed by GNU Global
(`GTAGS`, `GRTAGS`, `GPATH`). It shows syntax-highlighted source, and clicking a symbol jumps to its
definition or lists its references.

```
srcnavi ~/devel/src/github.com/torvalds/linux    # then open http://127.0.0.1:8080
```

The design, measurements and roadmap are in `source-navigator-plan.md` (Japanese). Read it before
making design decisions, and update it when a decision changes.

Status: steps 1-5 of the implementation steps in the plan are done. Of the future extension,
git blame, pull requests on GitHub, merge requests on GitLab, and mails on lore.kernel.org are done.

## Layout

- `main.go`: flags and startup.
- `internal/command`: runs external programs, streams their output, limits and cancels them.
- `internal/gtags`: queries `global`, parses its output, orders and pages results.
- `internal/git`: runs `git blame`, and follows lines past a commit. Local repositories only.
- `internal/forge`: finds pull requests on GitHub and merge requests on GitLab. Uses the network.
- `internal/lore`: finds the mails of kernel commits on lore.kernel.org. Uses the network.
- `internal/source`: safe file access and HTML rendering.
- `internal/browsertest`: tests of the web interface in Chrome.
- `internal/server`: HTTP API, cache, and the web interface in `web/`.

## Rules

- **Always write git commit messages in English.**
- **Always write comments in code in English.** This applies to every language, including Go,
  JavaScript, CSS, HTML and shell.

## Architecture

- A single Go binary. Highlighting uses `chroma`. HTML templates, CSS and plain JavaScript are
  bundled with `embed`. Do not add npm or a frontend build step.
- Render files on demand. Never pre-generate HTML for the whole tree.
- Query tags by running the `global` command. Do not read the tag databases directly.
- One process serves one source tree.
- Keep the code that runs and cancels external commands generic, not specific to `global`. It
  also runs `git`.

## Scale

Everything must work on the Linux kernel (about 97,000 files), not only on small trees.

- Never load a complete reference list. In the kernel, `ret` has about 640,000 references (42 MB).
  Stream the output of `global`, stop at 200 results, terminate the process, and load more on request.
- Load the file tree one directory level at a time.
- Keep rendered files in a size-bounded LRU cache keyed by path and modification time.
- Serve files over 2 MB without highlighting, in chunks of lines.
- Limit concurrent `global` processes, and cancel them when the request is cancelled.

Targets on the kernel: definition lookup within 0.1 s, first 200 references within 0.3 s, first view
of `kernel/sched/core.c` within 1 s.

## Working with `global`

- Use `--result=ctags-mod` for lookups. It prints `path<TAB>line<TAB>source text`.
- `-d` finds definitions and `-r` finds references. `-s` finds only symbols that have no definition
  in the tags, so it returns nothing for a name that is defined anywhere in the tree.
- `global -f`, `-fr` and `-fs` list the definitions, references and other symbols in one file. Use
  them to decide which identifiers become links.
- `global -f` parses the file again instead of reading the tags. It needs the label that `gtags` ran with,
  as in `--gtagslabel=pygments`. Without it, files of other parsers silently have no names, and `global -u`
  silently skips them. The tags do not record the label.
- Patterns are regular expressions, and `--literal` did not prevent this with `-d` in GNU Global 6.7.
  Accept only names that have the form of an identifier.
- Results are only as accurate as the tags. Symbols with the same name are not distinguished, and
  false definitions occur, so always handle multiple candidates.

## Security

- Listen on `127.0.0.1` only, and validate the `Host` header.
- Run external commands with an argument list, never through a shell.
- Reject paths and symbolic links that resolve outside the source root.
- Treat the source tree as read-only. Never run `gtags` or `global -u` on it automatically.
- Escape all source text and file names before putting them in HTML.
- Browsing must make no external network requests. The planned commit, PR/MR and mailing list lookup
  is the only exception: it needs the `-online` flag and runs only when the user asks for it. Send
  a token only to the server that it belongs to. Requests
  that cause network access must be POST and refuse other origins.

## Testing

- Cover the output parser, result limits and cancellation, and path validation with Go tests.
- For integration tests, run `gtags` on a small C tree in a temporary directory. Never use the user's
  real source trees as writable fixtures.
- Before finishing a change, run `gofmt -l .`, `go vet ./...` and `go test ./...`.
- `internal/browsertest` tests the web interface in Chrome, as a part of `go test ./...`. Add a test there
  for every UI change. The tests are skipped without Chrome, so check with
  `go test -v ./internal/browsertest` that they ran. `go test -short ./...` leaves them out.
- Tests must not use the network. Replace the `HTTP` field of the clients in `internal/forge` and
  `internal/lore` instead.
