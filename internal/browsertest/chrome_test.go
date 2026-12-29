package browsertest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// This file has a small client for the Chrome DevTools protocol. It talks to
// Chrome over a pair of pipes, so that no library is needed.

const patience = 15 * time.Second

type message struct {
	ID      int             `json:"id,omitempty"`
	Session string          `json:"sessionId,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type chrome struct {
	cmd  *exec.Cmd
	dir  string
	in   io.WriteCloser
	gone chan struct{} // Closed when Chrome ends.

	mu       sync.Mutex
	lastID   int
	waiting  map[int]chan message
	sessions map[string]*page
}

// findChrome returns the browser to test with. SRCNAVI_CHROME overrides it.
func findChrome() string {
	if p := os.Getenv("SRCNAVI_CHROME"); p != "" {
		return p
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func startChrome(path string) (*chrome, error) {
	dir, err := os.MkdirTemp("", "srcnavi-chrome-")
	if err != nil {
		return nil, err
	}
	fromUs, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	out, toUs, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c := &chrome{dir: dir, in: in, gone: make(chan struct{}), waiting: map[int]chan message{}, sessions: map[string]*page{}}
	c.cmd = exec.Command(path, "--headless=new", "--remote-debugging-pipe", "--user-data-dir="+dir,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-extensions",
		// Nothing but the server under test can be reached.
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
		"--window-size=1400,900", "about:blank")
	c.cmd.ExtraFiles = []*os.File{fromUs, toUs} // File descriptors 3 and 4.
	err = c.cmd.Start()
	fromUs.Close()
	toUs.Close()
	if err != nil {
		return nil, err
	}
	go c.read(out)
	return c, nil
}

func (c *chrome) read(out io.Reader) {
	defer close(c.gone)
	r := bufio.NewReader(out)
	for {
		b, err := r.ReadBytes(0) // Messages end with a zero byte.
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(bytes.TrimSuffix(b, []byte{0}), &m) != nil {
			continue
		}
		c.mu.Lock()
		answer, p := c.waiting[m.ID], c.sessions[m.Session]
		delete(c.waiting, m.ID)
		c.mu.Unlock()
		if answer != nil {
			answer <- m
		} else if p != nil {
			p.event(m)
		}
	}
}

func (c *chrome) call(session, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	answer := make(chan message, 1)
	c.mu.Lock()
	c.lastID++
	id := c.lastID
	c.waiting[id] = answer
	b, err := json.Marshal(message{ID: id, Session: session, Method: method, Params: raw})
	if err == nil {
		_, err = c.in.Write(append(b, 0))
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case m := <-answer:
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	case <-c.gone:
		return errors.New("Chrome ended early")
	case <-time.After(patience):
		return fmt.Errorf("%s: no answer from Chrome", method)
	}
}

func (c *chrome) stop() {
	c.call("", "Browser.close", struct{}{}, nil) // Killed below if this fails.
	select {
	case <-c.gone:
	case <-time.After(5 * time.Second):
		c.cmd.Process.Kill()
	}
	c.cmd.Wait()
	os.RemoveAll(c.dir)
}

type object = map[string]any

// page is one tab with its own storage.
type page struct {
	t       *testing.T
	c       *chrome
	session string
	base    string

	mu       sync.Mutex
	problems []string
	// expected has parts of console messages that are not failures.
	expected []string
}

// newPage opens the address base+path, and waits until the interface runs.
func newPage(t *testing.T, base, path string) *page {
	t.Helper()
	c := browser(t)
	p := &page{t: t, c: c, base: base}
	var context struct{ BrowserContextID string }
	var target struct{ TargetID string }
	var session struct{ SessionID string }
	must(t, c.call("", "Target.createBrowserContext", object{"disposeOnDetach": true}, &context))
	must(t, c.call("", "Target.createTarget", object{"url": "about:blank", "browserContextId": context.BrowserContextID, "newWindow": true, "width": 1400, "height": 900}, &target))
	must(t, c.call("", "Target.attachToTarget", object{"targetId": target.TargetID, "flatten": true}, &session))
	p.session = session.SessionID
	c.mu.Lock()
	c.sessions[p.session] = p
	c.mu.Unlock()
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("page at the end: %v", p.eval(`location.href + ' | status: ' + document.getElementById('status')?.textContent + ' | panel: ' + document.getElementById('panel')?.innerText.slice(0, 400)`))
		}
		p.mu.Lock()
		for _, s := range p.problems {
			t.Errorf("browser: %s", s)
		}
		p.mu.Unlock()
		c.call("", "Target.disposeBrowserContext", object{"browserContextId": context.BrowserContextID}, nil)
	})
	for _, domain := range []string{"Runtime", "Log", "Page", "Network"} {
		p.call(domain+".enable", object{})
	}
	p.call("Emulation.setFocusEmulationEnabled", object{"enabled": true})
	p.scheme("light")
	p.open(path)
	return p
}

func (p *page) call(method string, params object) {
	p.t.Helper()
	must(p.t, p.c.call(p.session, method, params, nil))
}

// event collects everything that a correct page does not do.
func (p *page) event(m message) {
	var problem string
	switch m.Method {
	case "Runtime.exceptionThrown":
		var e struct {
			ExceptionDetails struct {
				Text      string
				Exception struct{ Description string }
			}
		}
		json.Unmarshal(m.Params, &e)
		problem = e.ExceptionDetails.Text + " " + e.ExceptionDetails.Exception.Description
	case "Log.entryAdded":
		var e struct {
			Entry struct{ Level, Text, URL string }
		}
		json.Unmarshal(m.Params, &e)
		if e.Entry.Level == "error" {
			problem = e.Entry.Text + " " + e.Entry.URL
		}
	case "Network.requestWillBeSent":
		var e struct{ Request struct{ URL string } }
		json.Unmarshal(m.Params, &e)
		if u := e.Request.URL; !strings.HasPrefix(u, p.base+"/") {
			problem = "request to another site: " + u
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.expected {
		if strings.Contains(problem, s) {
			return
		}
	}
	if problem != "" {
		p.problems = append(p.problems, problem)
	}
}

// expect allows console messages that contain text.
func (p *page) expect(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expected = append(p.expected, text)
}

func (p *page) open(path string) {
	p.t.Helper()
	p.call("Page.navigate", object{"url": p.base + path})
	p.wait(`location.href.endsWith(` + quote(path) + `) && document.readyState === 'complete' && document.querySelector('#tree li') !== null`)
}

func (p *page) scheme(value string) {
	p.t.Helper()
	p.call("Emulation.setEmulatedMedia", object{"features": []object{{"name": "prefers-color-scheme", "value": value}}})
}

// eval returns the value of a JavaScript expression.
func (p *page) eval(js string) any {
	p.t.Helper()
	var r struct {
		Result           struct{ Value any }
		ExceptionDetails *struct{ Exception struct{ Description string } }
	}
	must(p.t, p.c.call(p.session, "Runtime.evaluate", object{"expression": js, "awaitPromise": true, "returnByValue": true}, &r))
	if r.ExceptionDetails != nil {
		p.t.Fatalf("%s: %s", js, r.ExceptionDetails.Exception.Description)
	}
	return r.Result.Value
}

// wait waits until a JavaScript expression is true.
func (p *page) wait(js string) {
	p.t.Helper()
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if p.eval(js) == true {
			return
		}
	}
	p.t.Fatalf("still not true: %s", js)
}

// check fails the test if an expression has another value.
func (p *page) check(js string, want any) {
	p.t.Helper()
	if n, ok := want.(int); ok {
		want = float64(n)
	}
	if got := p.eval(js); got != want {
		p.t.Errorf("%s\n got %v\nwant %v", js, got, want)
	}
}

const shift = 8 // The code of the Shift key in the protocol.

// click presses the mouse on an element, given as a JavaScript expression. As
// for a user, the element has to be on top. If it is not, it is scrolled into
// view.
func (p *page) click(js string, modifiers int) {
	p.t.Helper()
	find := `(async () => {
		const frame = () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
		await frame();
		const place = () => {
			const e = ` + js + `;
			if (!e) return null;
			const r = e.getBoundingClientRect();
			const at = [r.x + Math.min(r.width / 2, 30), r.y + r.height / 2];
			return e.contains(document.elementFromPoint(...at)) ? at : e;
		};
		let at = place();
		if (at && !Array.isArray(at)) {
			at.scrollIntoView({ block: 'center', inline: 'nearest' });
			await frame();
			at = place();
		}
		return Array.isArray(at) ? at : null;
	})()`
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		at, ok := p.eval(find).([]any)
		if !ok {
			continue
		}
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			p.call("Input.dispatchMouseEvent", object{"type": kind, "x": at[0], "y": at[1], "button": "left", "clickCount": 1, "modifiers": modifiers})
		}
		return
	}
	p.t.Fatalf("cannot click %s", js)
}

var keys = map[string]struct {
	code int
	text string
}{
	"Enter": {13, "\r"}, "Escape": {27, ""}, "ArrowUp": {38, ""}, "ArrowDown": {40, ""}, "/": {191, "/"}, "b": {66, "b"},
}

func (p *page) press(names ...string) {
	p.t.Helper()
	for _, name := range names {
		k := keys[name]
		p.call("Input.dispatchKeyEvent", object{"type": "keyDown", "key": name, "windowsVirtualKeyCode": k.code, "text": k.text})
		p.call("Input.dispatchKeyEvent", object{"type": "keyUp", "key": name, "windowsVirtualKeyCode": k.code})
	}
}

func (p *page) enter(text string) {
	p.t.Helper()
	p.call("Input.insertText", object{"text": text})
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
