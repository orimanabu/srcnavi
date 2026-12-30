package source

import (
	"strings"
	"testing"

	"github.com/orimanabu/srcnavi/internal/tagger"
)

func TestAssembly(t *testing.T) {
	tags := &tagger.FileTags{Syms: map[string]bool{"SYM": true}}
	link := `<a class="s">SYM</a>`
	for src, want := range map[string]string{
		"/* a\n * SYM */":              `<span class="kc"> * SYM */</span>`,
		"#include <a.h> /* c */":       `<span class="kp">#include </span><span class="ks">&lt;a.h&gt;</span> <span class="kc">/* c */</span>`,
		"#define SYM 1":                `<span class="kp">#define</span> ` + link + ` <span class="kn">1</span>`,
		"# ifdef SYM":                  `<span class="kp"># ifdef</span> ` + link,
		"# it's SYM":                   `<span class="kc"># it&#39;s SYM</span>`,
		"1:\tmov x0, #SYM // c":        "1:\t" + `<span class="kf">mov</span> x0, #` + link + ` <span class="kc">// c</span>`,
		"\tstp x0, [sp, #-16]!; b SYM": `<span class="kn">16</span>]!; <span class="kf">b</span> ` + link,
		"\tmovq $SYM, %rax # SYM":      `$` + link + `, %rax <span class="kc"># SYM</span>`,
		"\tldr r0, =SYM @ SYM":         `=` + link + ` <span class="kc">@ SYM</span>`,
		"\t.if (SYM | 0x10)":           `<span class="kw">.if</span> (` + link + ` | <span class="kn">0x10</span>)`,
		"\tcall .Lx\\@ ; jmp SYM":      `<span class="kf">jmp</span> ` + link,
		"a ## b SYM":                   `## b ` + link,
		"SYM:":                         link + ":",
		"\t.ascii \"SYM # x\"":         `<span class="ks">&#34;SYM # x&#34;</span>`,
		"\t.ascii \"open\nSYM":         `<span class="kf">` + link + `</span>`,
		"/* open\nSYM":                 `<span class="kc">SYM`,
	} {
		for _, name := range []string{"a.S", "dir/a.s"} {
			out := Render(name, strings.Split(src, "\n"), tags)
			if !strings.Contains(out, want) {
				t.Errorf("%s: %q\n got %s\nwant %s", name, src, out, want)
			}
			checkText(t, out, src+"\n")
		}
	}
}

func TestLinkerScript(t *testing.T) {
	src := "/* c */\n#ifdef X\n\t.data : ALIGN(0x1000) { *(.data) }\n#endif\n"
	for _, name := range []string{"vmlinux.lds.S", "a.lds", "vmlinux.lds.h"} {
		out := Render(name, strings.Split(strings.TrimSuffix(src, "\n"), "\n"), nil)
		for _, want := range []string{`<span class="kc">/* c */</span>`, `<span class="kp">#ifdef X`, `<span class="kn">0x1000</span>`} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %s in %s", name, want, out)
			}
		}
	}
}
