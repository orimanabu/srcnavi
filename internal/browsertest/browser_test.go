package browsertest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/orimanabu/srcnavi/internal/ctags"
)

// JavaScript helpers for the tests.

// symbol is a link in the source view.
func symbol(line int, name string) string {
	return fmt.Sprintf(`[...(document.querySelector('.l i[data-n="%d"]')?.parentNode.querySelectorAll('a') ?? [])].find((a) => a.textContent === %s)`, line, quote(name))
}

func number(line int) string { return fmt.Sprintf(`document.querySelector('.l i[data-n="%d"]')`, line) }

// visible tells whether a line can be seen. It allows for a fraction of a
// pixel, since the height of the panel is not a whole number.
func visible(line int) string {
	return fmt.Sprintf(`(() => {
		const e = %s;
		if (!e) return false;
		const r = e.getBoundingClientRect(), c = document.getElementById('code').getBoundingClientRect();
		return r.top >= c.top - 1 && r.bottom <= c.bottom + 1;
	})()`, number(line))
}

func text(selector string) string {
	return `(document.querySelector(` + quote(selector) + `)?.textContent ?? '')`
}

func button(label string) string {
	return `[...document.querySelectorAll('#panel button')].find((b) => b.textContent === ` + quote(label) + `)`
}

const (
	address = `decodeURIComponent(location.pathname + location.hash)`
	results = `[...document.querySelectorAll('#results h3, #results h3 ~ a')].map((e) => e.tagName === 'H3' ? e.textContent : e.firstChild.textContent).join(' ')`
	marked  = `[...document.querySelectorAll('.l.on i')].map((e) => e.dataset.n).join(' ')`
	panel   = `!document.getElementById('panel').hidden`
)

// lines returns n lines of filler.
func lines(n int) string { return strings.Repeat("/* filler */\n", n) }

func TestFollowSymbols(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{
		// The call is near the end, where an opening panel would cover it.
		"src/main.c": lines(97) + "int main(void)\n{\n\treturn target(1);\n}\n",
		"lib/lib.c":  lines(199) + "int target(int arg)\n{\n\treturn arg;\n}\nint again(void) { return target(2); }\n",
	})
	p := newPage(t, tr.serve(nil), "/src/src/main.c#L100")
	p.wait(visible(100))
	p.check(marked, "100")
	p.wait(`document.querySelector('#tree [aria-current]')?.textContent === 'main.c'`)

	p.click(symbol(100, "target"), 0)
	p.wait(address + ` === '/src/lib/lib.c#L200'`)
	p.wait(visible(200))
	p.check(panel, false)

	p.click(symbol(200, "target"), 0)
	p.wait(results + ` === 'lib/lib.c 204 src/main.c 100'`)
	p.check(visible(200), true)
	p.check(text("#count"), "2")
	p.check(text("#results mark"), "target")

	p.click(`document.querySelector('#results a[href="/src/src/main.c#L100"]')`, 0)
	p.wait(address + ` === '/src/src/main.c#L100'`)
	p.wait(visible(100))

	// Back returns to the clicked place, also where the panel now covers it.
	p.eval(`history.back()`)
	p.wait(address + ` === '/src/lib/lib.c#L200'`)
	p.wait(visible(200))
	p.eval(`history.back()`)
	p.wait(address + ` === '/src/src/main.c#L100'`)
	p.wait(visible(100))

	p.press("Escape")
	p.check(panel, false)
	p.click(symbol(100, "target"), shift)
	p.wait(results + ` === 'src/main.c 100 lib/lib.c 204'`)
	p.check(address, "/src/src/main.c#L100")
	p.wait(visible(100))

	// A name without a definition lists where it occurs.
	p.open("/src/lib/lib.c#L200")
	p.click(symbol(202, "arg"), 0)
	p.wait(text("#tabs") + ` === 'Occurrences'`)
	p.check(results, "lib/lib.c 200 202")
}

func TestSelectLines(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{"a.c": lines(300) + "int a;\n"})
	p := newPage(t, tr.serve(nil), "/src/a.c")
	p.wait(number(301) + ` !== null`)
	// The last block is short and not visible yet. It must not add blank space.
	p.check(`document.getElementById('code').scrollHeight`, 301*20)
	p.click(number(5), 0)
	p.check(address, "/src/a.c#L5")
	p.click(number(8), shift)
	p.check(address, "/src/a.c#L5-L8")
	p.check(marked, "5 6 7 8")
	p.click(number(3), 0)
	p.check(marked, "3")
	p.open("/src/a.c#L250-L252")
	p.wait(visible(250))
	p.check(marked, "250 251 252")
}

func TestAssembly(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{
		"entry.S":       "/* Start here. */\n#include \"def.h\"\n\t.text\nENTRY(start)\n\tmov x0, #1\n",
		"vmlinux.lds.S": "/* Layout */\nSECTIONS { . = 0x1000; }\n",
		"def.h":         "\n",
		"use.c":         "void f(void) { start(); }\n",
	})
	p := newPage(t, tr.serve(nil), "/src/vmlinux.lds.S")
	p.wait(text(".l .kc") + ` === '/* Layout */'`)
	p.check(text(".l .kn"), "0x1000")
	p.open("/src/entry.S")
	p.wait(text(".l .kc") + ` === '/* Start here. */'`)
	p.check(text(".l .kw"), ".text")
	p.check(text(".l .kf"), "ENTRY")
	p.click(symbol(4, "start"), 0)
	p.wait(results + ` === 'use.c 1'`)
}

func TestManyResults(t *testing.T) {
	t.Parallel()
	calls := strings.Repeat("\tmany();\n", 150)
	tr := newTree(t, files{
		"a/def.c": "void many(void)\n{\n}\n",
		"b/def.c": "void many(void)\n{\n}\n",
		"b/use.c": "void b(void)\n{\n" + calls + "}\n",
		"c/use.c": "void c(void)\n{\n" + calls + "}\n",
		// This file sorts before the open one, but must come after it.
		"c/other.c": "void o(void)\n{\n\tmany();\n}\n",
	})
	p := newPage(t, tr.serve(nil), "/src/c/use.c")
	p.click(symbol(3, "many"), 0)
	p.wait(results + ` === 'a/def.c 1 b/def.c 1'`)
	p.check(text("#tabs [aria-selected=true]"), "Definitions")

	p.click(button("References"), 0)
	p.wait(text("#count") + ` === '200+'`)
	p.check(`[...document.querySelectorAll('#results h3')].map((e) => e.textContent).join()`, "c/use.c,c/other.c,b/use.c")
	p.click(`document.getElementById('more')`, 0)
	p.wait(text("#count") + ` === '301'`)
	p.check(`document.querySelectorAll('#results h3 ~ a').length`, 301)
	p.check(`document.getElementById('more')`, nil)

	p.click(`document.getElementById('dir')`, 0)
	p.enter("b/")
	p.press("Enter")
	p.wait(text("#count") + ` === '150'`)
	p.check(`[...document.querySelectorAll('#results h3')].map((e) => e.textContent).join()`, "b/use.c")

	p.expect("400 (Bad Request)")
	p.click(`document.getElementById('dir')`, 0)
	p.enter("none")
	p.press("Enter")
	p.wait(text("#status") + `.includes('no such directory')`)
}

func TestLargeFile(t *testing.T) {
	t.Parallel()
	const last = 50_026 // The last block is shorter than the others.
	var b strings.Builder
	for i := 1; i <= last; i++ {
		fmt.Fprintf(&b, "#define REGISTER_%05d 0x%08x /* a long comment */\n", i, i)
	}
	tr := newTree(t, files{"big.h": b.String(), "use.c": "int x = REGISTER_50026;\n"})
	p := newPage(t, tr.serve(nil), "/src/big.h#L30000")
	p.wait(visible(30000))
	p.wait(marked + ` === '30000'`)
	p.check(`document.querySelectorAll('.l').length <= 2000`, true)

	p.eval(`document.getElementById('code').scrollTop = 1e9`)
	p.wait(visible(last))
	p.check(`document.getElementById('code').scrollHeight`, last*20)
	p.wait(number(30000) + ` === null`) // Parts far away are released.

	// Its own definition is the only one, so the references are shown.
	p.click(symbol(last, "REGISTER_50026"), 0)
	p.wait(results + ` === 'use.c 1'`)
	p.click(`document.querySelector('#results a')`, 0)
	p.wait(address + ` === '/src/use.c#L1'`)
	p.click(symbol(1, "REGISTER_50026"), 0)
	p.wait(address + ` === '/src/big.h#L50026'`)
	p.wait(visible(last))
}

func TestFinder(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{
		"net/core.c":  "int net_open(void) { return 0; }\nint net_close(void) { return 0; }\n",
		"core/net.c":  "int other;\n",
		"docs/net.md": "text\n",
	})
	p := newPage(t, tr.serve(nil), "/")
	const hits = `[...document.querySelectorAll('.hit')].map((e) => e.textContent).join(' ')`
	const chosen = `document.querySelector('.hit[aria-selected]')?.textContent`

	p.press("/")
	p.check(`document.activeElement.id + document.activeElement.value`, "query")
	p.enter("net")
	p.wait(hits + ` === 'net_close net_open core/net.c docs/net.md net/core.c'`)
	p.check(chosen, "net_close")
	p.press("ArrowDown", "ArrowDown")
	p.check(chosen, "core/net.c")
	p.press("ArrowUp", "ArrowUp", "ArrowUp")
	p.check(chosen, "net/core.c")
	p.press("Escape")
	p.check(`document.getElementById('hits').hidden`, true)

	// Enter waits for the results of the text, even right after typing.
	p.press("/")
	p.enter("net core.c")
	p.press("Enter")
	p.wait(address + ` === '/src/net/core.c'`)
	p.press("/")
	p.enter("net_close")
	p.press("Enter")
	p.wait(address + ` === '/src/net/core.c#L2'`)

	p.press("/")
	p.enter("nothing like this")
	p.wait(text("#hits") + ` === 'No matches.'`)
}

func TestBrowseTree(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{"one/two/a.c": "int a;\n", "b.c": "int b;\n", "z/c.c": "int c;\n"})
	p := newPage(t, tr.serve(nil), "/")
	const names = `[...document.querySelectorAll('#tree button, #tree a')].map((e) => e.textContent).join(' ')`
	item := func(path string) string { return `document.querySelector('#tree [data-path="` + path + `"]')` }
	p.check(names, "one z GPATH GRTAGS GTAGS b.c")
	p.click(item("one"), 0)
	p.click(item("one/two"), 0)
	p.click(item("one/two/a.c"), 0)
	p.wait(address + ` === '/src/one/two/a.c'`)
	p.wait(text(".l") + `.startsWith('int a;')`)
	p.click(item("one"), 0)
	p.check(item("one/two")+`.checkVisibility()`, false)
}

func TestTheme(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{"a.c": "int a;\n"})
	p := newPage(t, tr.serve(nil), "/src/a.c")
	const background = `getComputedStyle(document.body).backgroundColor`
	light := p.eval(background)
	p.scheme("dark")
	dark := p.eval(background)
	if light == dark {
		t.Fatalf("the theme does not follow the system: %v", light)
	}
	theme := `document.getElementById('theme')`
	p.click(theme, 0)
	p.check(text("#theme"), "Theme: light")
	p.check(background, light)
	p.open("/src/a.c?again")
	p.check(background, light)
	p.click(theme, 0)
	p.scheme("light")
	p.check(background, dark)
	p.click(theme, 0)
	p.check(text("#theme"), "Theme: auto")
	p.check(background, light)
}

func TestNotices(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{
		"fresh.c": "int fresh;\n", "stale.c": "int stale;\n", "notes.txt": "fresh\n", "empty.c": "", "data.bin": "a\x00b",
	})
	base := tr.serve(nil)
	later := time.Now().Add(time.Hour)
	must(t, os.Chtimes(filepath.Join(tr.dir, "stale.c"), later, later))
	p := newPage(t, base, "/src/fresh.c")
	p.wait(symbol(1, "fresh") + ` !== undefined`)
	p.check(text("#notice"), "")
	p.open("/src/stale.c")
	p.wait(text("#notice") + `.includes('global -u')`)
	p.open("/src/notes.txt")
	p.wait(text("#notice") + `.includes('Not in the tags')`)
	p.check(`document.querySelectorAll('.l a').length`, 0)
	p.open("/src/empty.c")
	p.wait(text("#code") + ` === 'This file is empty.'`)
	p.open("/src/data.bin")
	p.wait(text("#code") + ` === 'This is a binary file.'`)
	p.expect("404 (Not Found)")
	p.open("/src/none.c")
	p.wait(text("#code") + `.startsWith('none.c: ')`)
}

func TestLabel(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{
		// The label "extra" also reads files ending in .zz as C.
		"gtags.conf": "default:\\\n\t:langmap=c\\:.c.h:\nextra:\\\n\t:langmap=c\\:.c.h.zz:\n",
		"a.zz":       "int zz(void)\n{\n\treturn 0;\n}\n",
		"use.zz":     "int use(void)\n{\n\treturn zz();\n}\n",
	})
	tr.run("gtags", "--gtagslabel=extra")
	p := newPage(t, tr.start(nil, ""), "/src/use.zz")
	p.wait(text("#notice") + `.includes('-gtagslabel')`)
	p.check(`document.querySelectorAll('.l a').length`, 0)

	p = newPage(t, tr.start(nil, "extra"), "/src/use.zz")
	p.click(symbol(3, "zz"), 0)
	p.wait(address + ` === '/src/a.zz#L1'`)
	p.check(text("#notice"), "")
	later := time.Now().Add(time.Hour)
	must(t, os.Chtimes(filepath.Join(tr.dir, "use.zz"), later, later))
	p.open("/src/use.zz")
	p.wait(text("#notice") + `.includes('"global -u --gtagslabel=extra"')`)
}

func TestCtags(t *testing.T) {
	t.Parallel()
	tr := newTree(t, files{
		"main.c":  "#include \"lib.h\"\nint main(void)\n{\n\treturn twice() + once();\n}\n",
		"lib.c":   lines(99) + "int once(void) { return 1; }\n",
		"x/dup.c": "int twice(void) { return 2; }\n",
		"y/dup.c": "int twice(void) { return 2; }\n",
		"note.md": "Call once or twice.\n",
		"tags": "!_TAG_FILE_SORTED\t1\t//\n" +
			"main\tmain.c\t/^int main(void)$/;\"\tf\n" +
			"once\tlib.c\t/^int once(void) { return 1; }$/;\"\tf\n" +
			"return\tlib.c\t1;\"\td\n" + // Some trees do this.
			"twice\tx/dup.c\t/^int twice(void) { return 2; }$/;\"\tf\n" +
			"twice\ty/dup.c\t/^int twice(void) { return 2; }$/;\"\tf\n",
	})
	tags, err := ctags.Open(tr.dir)
	must(t, err)
	p := newPage(t, tr.startWith(tags, nil), "/src/main.c")
	p.wait(symbol(4, "once") + ` !== undefined`)
	p.check(`[...document.querySelectorAll('.l a')].map((e) => e.textContent).join(' ')`, "main twice once")

	p.click(symbol(4, "once"), 0)
	p.wait(address + ` === '/src/lib.c#L100'`)
	p.wait(visible(100))

	p.open("/src/main.c")
	p.click(symbol(4, "twice"), 0)
	p.wait(results + ` === 'x/dup.c 1 y/dup.c 1'`)
	p.check(text("#tabs"), "Definitions")

	// There are no references, so the definitions are shown instead.
	p.click(symbol(2, "main"), 0)
	p.wait(results + ` === 'main.c 2'`)
	p.check(text("#tabs"), "Definitions")
	p.click(symbol(4, "once"), shift)
	p.wait(results + ` === 'lib.c 100'`)
	p.check(address, "/src/main.c")

	p.press("/")
	p.enter("onc")
	p.wait(`[...document.querySelectorAll('.hit')].map((e) => e.textContent).join() === 'once'`)
	p.press("Escape")

	later := time.Now().Add(time.Hour)
	must(t, os.Chtimes(filepath.Join(tr.dir, "note.md"), later, later))
	p.open("/src/note.md")
	p.wait(text("#notice") + `.includes('run "ctags" again')`)
	p.check(`document.querySelectorAll('.l a').length`, 0)
}

func TestTextIsNotMarkup(t *testing.T) {
	t.Parallel()
	const evil = `<img src=x onerror=document.title='owned'>`
	name := "<b>&'\" %41#?.c"
	source := "int f(void) { return g(); } // " + evil + "\n"
	tr := newTree(t, files{name: source, "g.c": "int g(void) { return 0; }\n"})
	tr.run("git", "init", "-q")
	tr.commit(evil + "\n\n" + evil)
	p := newPage(t, tr.serve(nil), "/")
	p.click(`document.querySelector('#tree a[data-path^="<b>"]')`, 0)
	p.wait(text(".l") + ` === ` + quote(source))
	p.check(text("#path"), name)
	p.click(symbol(1, "g"), shift)
	p.wait(text("#results h3") + ` === ` + quote(name))
	p.click(number(1), 0)
	p.press("b")
	p.wait(text(".commit strong") + ` === ` + quote(evil))
	p.click(button("Message"), 0)
	p.wait(text("#results pre") + ` === ` + quote(evil+"\n\n"+evil))
	p.check(`document.querySelectorAll('img, b').length`, 0)
}

// history makes a file whose second commit only changes the indentation.
func history(t *testing.T, remote string) *tree {
	t.Helper()
	tr := newTree(t, files{"a.c": lines(50) + "int f(void)\n{\nreturn 1;\n}\n"})
	tr.run("git", "init", "-q")
	tr.commit("Add f")
	tr.write(files{"a.c": lines(50) + "int f(void)\n{\n\treturn 1;\n}\n"})
	tr.commit("Indent f\n\nNo other change.")
	if remote != "" {
		tr.run("git", "remote", "add", "origin", remote)
	}
	return tr
}

func TestBlame(t *testing.T) {
	t.Parallel()
	tr := history(t, "")
	p := newPage(t, tr.serve(nil), "/src/a.c")
	const commits = `[...document.querySelectorAll('.commit strong')].map((e) => e.textContent).join()`
	p.wait(number(1) + ` !== null`)
	p.check(`document.getElementById('blame').hidden`, true)
	p.click(number(52), 0)
	p.click(number(53), shift)
	p.check(text("#blame"), "Blame L52-L53")
	p.click(`document.getElementById('blame')`, 0)
	p.wait(commits + ` === 'Add f,Indent f'`)
	p.check(text("#name"), "a.c L52-L53")
	p.check(text("#count"), "2 commits")
	p.wait(visible(52))
	p.check(`document.querySelector('.commit a')`, nil)

	p.click(`document.querySelectorAll('.commit button')[1]`, 0) // The message of the second commit.
	p.wait(`document.querySelector('#results pre')?.textContent === 'Indent f\n\nNo other change.'`)

	p.click(button("Blame before this"), 0)
	p.wait(commits + ` === 'Add f'`)
	p.check(text(".old code"), "return 1;")
	p.check(button("Blame before this")+` === undefined`, true)
	p.click(`document.getElementById('back')`, 0)
	p.wait(commits + ` === 'Add f,Indent f'`)

	p.press("Escape")
	p.click(number(1), 0)
	p.press("b")
	p.wait(text("#name") + ` === 'a.c L1'`)
	// The panel for symbols works as before.
	p.click(symbol(51, "f"), 0)
	p.wait(text("#tabs") + ` === 'DefinitionsReferences'`)
	p.check(`document.getElementById('dir').hidden`, false)
}

func TestLookups(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		remote, button string
		answers        files // By a part of the address.
		link, found    string
	}{
		"GitHub": {
			"git@github.com:o/r.git", "Find PR", files{
				"https://api.github.com/repos/o/r/commits/": `[{"number":7,"title":"Fix <f>","state":"closed","html_url":"https://github.com/o/r/pull/7","created_at":"2026-03-01T00:00:00Z","merged_at":"2026-03-05T00:00:00Z","user":{"login":"ann"}}]`,
			}, "https://github.com/o/r/commit/", "PR o/r#7 Fix <f> merged 2026-03-05 by ann https://github.com/o/r/pull/7",
		},
		"GitLab": {
			"ssh://git@ssh.gitlab.example.com/me/r.git", "Find MR", files{
				"https://gitlab.example.com/api/v4/projects/g%2Fr/repository/commits/": `[{"iid":3,"title":"Fix f","state":"merged","web_url":"https://gitlab.example.com/g/r/-/merge_requests/3","created_at":"2026-03-01T00:00:00Z","merged_at":"2026-03-05T00:00:00Z","author":{"username":"ann"}}]`,
				"https://gitlab.example.com/api/v4/projects/me%2Fr":                    `{"forked_from_project":{"path_with_namespace":"g/r"}}`,
			}, "https://gitlab.example.com/me/r/-/commit/", "MR g/r!3 Fix f merged 2026-03-05 by ann https://gitlab.example.com/g/r/-/merge_requests/3",
		},
		"kernel": {
			"https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git", "Find mail", files{
				"https://lore.kernel.org/all/?q=dt%3A": `<feed xmlns="http://www.w3.org/2005/Atom"><entry><author><name>Ann</name><email>ann@example.com</email></author><title>[PATCH] Indent f</title><updated>2026-03-04T12:00:00Z</updated><link href="https://lore.kernel.org/all/1@x/"/></entry></feed>`,
			}, "", "LKML [PATCH] Indent f 2026-03-04 Ann (same subject, author, date) https://lore.kernel.org/all/1@x/",
		},
		"candidate": {
			"https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git", "Find mail", files{
				"https://lore.kernel.org/all/?q=dt%3A":      `<feed xmlns="http://www.w3.org/2005/Atom"><entry><author><name>Ann</name><email>ann@example.com</email></author><title>[PATCH] Other</title><updated>2026-03-04T12:00:00Z</updated><link href="https://lore.kernel.org/all/2@x/"/></entry></feed>`,
				"https://lore.kernel.org/all/?q=s%3A":       `<feed xmlns="http://www.w3.org/2005/Atom"></feed>`,
				"https://lore.kernel.org/all/?q=patchid%3A": `<feed xmlns="http://www.w3.org/2005/Atom"></feed>`,
			}, "", "LKML Candidate [PATCH] Other 2026-03-04 Ann (same author, date) https://lore.kernel.org/all/2@x/",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			failing := make(chan bool, 1)
			failing <- true // Only the first request fails.
			tr := history(t, tc.remote)
			p := newPage(t, tr.serve(network(func(url string) (int, string) {
				select {
				case <-failing:
					return 500, "{}"
				default:
				}
				for part, body := range tc.answers {
					if strings.HasPrefix(url, part) {
						return 200, body
					}
				}
				t.Errorf("unexpected request %s", url)
				return 404, "{}"
			})), "/src/a.c#L53")
			p.wait(marked + ` === '53'`)
			p.press("b")
			p.wait(text(".commit strong") + ` === 'Indent f'`)
			p.check(`(document.querySelector('.commit a')?.href ?? '').replace(/[0-9a-f]{40}$/, '')`, tc.link)

			p.expect("502 (Bad Gateway)")
			p.click(button(tc.button), 0)
			p.wait(text("#status") + `.includes('Internal Server Error')`)
			p.click(button(tc.button), 0)
			p.wait(`document.querySelector('.found') !== null`)
			p.check(`[...document.querySelectorAll('.found a')].map((a) => a.textContent.replace(/\s+/g, ' ') + ' ' + a.href).join('\n')`, tc.found)
			p.check(`[...document.querySelectorAll('.found a, .commit a')].every((a) => a.target === '_blank' && a.rel.includes('noopener'))`, true)
			p.check(button(tc.button)+` === undefined`, true)
			p.check(`document.querySelector('.found a').classList.contains('unsure')`, name == "candidate")
			// The result stands out from the source lines around it.
			p.check(`getComputedStyle(document.querySelector('.found a')).backgroundColor !== getComputedStyle(document.body).backgroundColor`, true)
			p.check(`(() => { const r = document.querySelector('.found').getBoundingClientRect(), b = document.getElementById('results').getBoundingClientRect(); return r.top >= b.top - 1 && r.bottom <= b.bottom + 1; })()`, true)
		})
	}
	t.Run("offline", func(t *testing.T) {
		t.Parallel()
		p := newPage(t, history(t, "https://github.com/o/r").serve(nil), "/src/a.c#L53")
		p.wait(marked + ` === '53'`)
		p.press("b")
		p.wait(text(".commit strong") + ` === 'Indent f'`)
		p.check(`document.querySelector('.commit a').href.startsWith('https://github.com/o/r/commit/')`, true)
		p.check(`[...document.querySelectorAll('.commit button')].map((b) => b.textContent).join()`, "Message,Blame before this")
	})
}
