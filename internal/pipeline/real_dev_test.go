package pipeline

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// output is what a command has said so far.
type output struct {
	lock sync.Mutex
	said bytes.Buffer
}

func (o *output) Write(b []byte) (int, error) {
	o.lock.Lock()
	defer o.lock.Unlock()
	return o.said.Write(b)
}

func (o *output) String() string {
	o.lock.Lock()
	defer o.lock.Unlock()
	return o.said.String()
}

// live is a typescript.sh dev that runs.
type live struct {
	t              *testing.T
	cmd            *exec.Cmd
	out            *output
	tool, name     string // of the program for containers, and of Vite's container
	port           string
	ended          chan error
	stoppedAlready bool
}

// dev starts typescript.sh dev web, and waits until it shows the app.
func (s *sandbox) dev() *live {
	s.t.Helper()
	l := &live{t: s.t, out: &output{}, ended: make(chan error, 1)}
	l.cmd = exec.Command("bash", filepath.Join(s.repo, "rdk-managed/pipeline/typescript.sh"), "dev", "web")
	l.cmd.Env = append(os.Environ(), s.env...)
	l.cmd.Stdout, l.cmd.Stderr = l.out, l.out
	if err := l.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	go func() { l.ended <- l.cmd.Wait() }()
	s.t.Cleanup(func() { l.stop(syscall.SIGTERM) })
	l.says("is at http://localhost:")
	l.port = regexp.MustCompile(`http://localhost:(\d+)/`).FindStringSubmatch(l.out.String())[1]
	for _, tool := range []string{"docker", "podman"} {
		out, _ := exec.Command(tool, "ps", "--format", "{{.Names}} {{.Ports}}").Output()
		if m := regexp.MustCompile(`(?m)^(\S+)-relay .*127\.0\.0\.1:` + l.port + `->`).FindSubmatch(out); m != nil {
			l.tool, l.name = tool, string(m[1])
			return l
		}
	}
	s.t.Fatal("there is no relay for the port ", l.port)
	return nil
}

func (l *live) says(want string) {
	l.t.Helper()
	l.until("it says "+want, func() bool { return strings.Contains(l.out.String(), want) })
}

func (l *live) until(what string, f func() bool) {
	l.t.Helper()
	for end := time.Now().Add(2 * time.Minute); !f(); time.Sleep(100 * time.Millisecond) {
		select {
		case err := <-l.ended:
			l.stoppedAlready = true
			l.t.Fatalf("not %s, and it ended: %v\n%s", what, err, l.out)
		default:
		}
		if time.Now().After(end) {
			l.t.Fatalf("not %s in two minutes:\n%s", what, l.out)
		}
	}
}

// stop ends it with a signal, after which nothing of it may be left.
func (l *live) stop(with syscall.Signal) {
	l.t.Helper()
	if l.stoppedAlready {
		return
	}
	l.stoppedAlready = true
	_ = l.cmd.Process.Signal(with)
	select {
	case <-l.ended:
	case <-time.After(time.Minute):
		l.t.Fatalf("%v did not stop it:\n%s", with, l.out)
	}
	if l.name == "" {
		return
	}
	for _, list := range [][]string{{"ps", "-a", "--format", "{{.Names}}"}, {"volume", "ls", "-q"}, {"network", "ls", "--format", "{{.Name}}"}} {
		if out, err := exec.Command(l.tool, list...).CombinedOutput(); err != nil || strings.Contains(string(out), l.name) {
			l.t.Errorf("after %v, %v has: %v\n%s", with, list, err, out)
		}
	}
}

// get asks for a page. A code of 0 is no answer.
func (l *live) get(path string, headers ...string) (int, string, http.Header) {
	l.t.Helper()
	r, err := http.NewRequest("GET", "http://127.0.0.1:"+l.port+path, nil)
	if err != nil {
		l.t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
		if headers[i] == "Host" {
			r.Host = headers[i+1]
		}
	}
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}} // no proxy
	reply, err := client.Do(r)
	if err != nil {
		return 0, err.Error(), nil
	}
	defer func() { _ = reply.Body.Close() }()
	body, _ := io.ReadAll(reply.Body)
	return reply.StatusCode, string(body), reply.Header
}

// token is what Vite gives its own page, to open a websocket with.
func (l *live) token() string {
	l.t.Helper()
	_, client, _ := l.get("/@vite/client")
	token := regexp.MustCompile(`wsToken = "([^"]+)"`).FindStringSubmatch(client)
	if token == nil {
		l.t.Fatal("Vite's client has no token")
	}
	return token[1]
}

// socket asks for a websocket, as a page of the origin would, and has the start of the answer.
func (l *live) socket(path, host, origin string) (net.Conn, string) {
	l.t.Helper()
	conn, err := net.Dial("tcp", "127.0.0.1:"+l.port)
	if err != nil {
		l.t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	_, _ = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Protocol: vite-hmr\r\n\r\n", path, host, origin, base64.StdEncoding.EncodeToString(make([]byte, 16)))
	b := make([]byte, 1024)
	n, _ := conn.Read(b)
	return conn, string(b[:n])
}

// js runs a script in one of the two containers, as something bad in there would.
func (l *live) js(container, script string) string {
	l.t.Helper()
	out, err := exec.Command(l.tool, "exec", container, "node", "-e", script).CombinedOutput()
	if err != nil {
		l.t.Fatalf("exec: %v\n%s", err, out)
	}
	return string(out)
}

func TestRealDevFollowsTheApp(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	s.write("typescript/web/.env", "VITE_SECRET=planted\n")
	s.write("secret.txt", "planted\n")
	l := s.dev()

	code, page, _ := l.get("/")
	if code != 200 || !strings.Contains(page, "/@vite/client") {
		t.Fatalf("%d: %s", code, page)
	}
	shows := func(path, want string) {
		t.Helper()
		l.until(path+" has "+want, func() bool { _, got, _ := l.get(path); return strings.Contains(got, want) })
	}
	shows("/src/main.ts", "/src/app.ts")
	shows("/src/app.ts", "It works")
	browser, _ := l.socket("/?token="+l.token(), "localhost:"+l.port, "http://localhost:"+l.port)
	s.write("typescript/web/src/app.ts", strings.Replace(s.file(filepath.Join(s.repo, "typescript/web/src/app.ts")), "It works", "It is new", 1))
	told := ""
	for b := make([]byte, 1024); !strings.Contains(told, "full-reload"); {
		n, err := browser.Read(b)
		if err != nil {
			t.Fatalf("the page is not told to load again: %v: %q", err, told)
		}
		told += string(b[:n])
	}
	_ = browser.Close()
	shows("/src/app.ts", "It is new")
	s.write("typescript/web/public/new.txt", "it is public")
	shows("/new.txt", "it is public")

	// As editors do that put a new file in the place of the old one.
	index := filepath.Join(s.repo, "typescript/web/index.html")
	s.write("typescript/web/new.html", strings.Replace(s.file(index), "<title>", "<title>Changed ", 1))
	if err := os.Rename(filepath.Join(s.repo, "typescript/web/new.html"), index); err != nil {
		t.Fatal(err)
	}
	shows("/", "<title>Changed ")

	// A link leads to a place in the container, where there is nothing of the project.
	src := filepath.Join(s.repo, "typescript/web/src")
	for name, to := range map[string]string{"near.txt": "../../../secret.txt", "far.txt": filepath.Join(s.repo, "secret.txt"), "env.txt": "../.env"} {
		if err := os.Symlink(to, filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/src/near.txt", "/src/far.txt", "/src/env.txt", "/src/near.txt?raw", "/.env", "/@fs" + s.repo + "/secret.txt", "/@fs/w/app/.env", "/@fs/proc/self/environ", "/src/../../../../etc/passwd"} {
		if code, got, _ := l.get(path); strings.Contains(got, "planted") || strings.Contains(got, "root:") || strings.Contains(got, "NODE_VERSION") {
			t.Errorf("%s: %d: %s", path, code, got)
		}
	}
	if got := l.js(l.name, `for (const f of ["/w/app/src/near.txt", "/w/app/src/far.txt", "/w/app/src/env.txt", "/w/app/.env"]) try { console.log(require("fs").readFileSync(f, "utf8")) } catch (e) { console.log(e.code) }`); !regexp.MustCompile(`^ENOENT\n(ENOENT|EACCES)\nENOENT\nENOENT\n$`).MatchString(got) { // EACCES only under /root, as the image has one of its own
		t.Errorf("the links lead to %s", got)
	}

	s.write("typescript/web/package.json", s.file(filepath.Join(s.repo, "typescript/web/package.json"))+"\n")
	l.says("the packages of web changed")
	if n := strings.Count(l.out.String(), "start it again"); n != 1 {
		t.Errorf("it says %d times to start again", n)
	}

	// Ctrl-C.
	l.stop(syscall.SIGINT)
	mustNotContain(t, "dev", l.out.String(), "error:")
}

// The sample is what the app gets instead of the settings of an environment, and the only file more
// that Vite's container sees.
func TestRealDevShowsTheSample(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	s.withSample()
	s.write("typescript/web/other.json", "{\"a\": \"planted\"}")
	l := s.dev()
	shows := func(path, want string) {
		t.Helper()
		l.until(path+" has "+want, func() bool { _, got, _ := l.get(path); return strings.Contains(got, want) })
	}
	shows("/", `<meta name="settings" content="/settings.sample.json"`)
	shows("/", `<meta name="limit" content="https://api.example.com openid email"`)
	if code, got, header := l.get("/settings.sample.json"); code != 200 || got != sampleSettings || !strings.HasPrefix(header.Get("Content-Type"), "application/json") {
		t.Errorf("%d %q %s", code, header, got)
	}
	if _, got, _ := l.get("/other.json"); strings.Contains(got, "planted") {
		t.Error("another file is there")
	}
	if got := l.js(l.name, `const fs = require("fs"); console.log(fs.readdirSync("/w/app").sort().join()); try { fs.writeFileSync("/w/app/settings.sample.json", "x") } catch (e) { console.log(e.code) }`); !regexp.MustCompile(`^index\.html,(node_modules,)?package\.json,public,settings\.sample\.json,src\nEROFS\n$`).MatchString(got) {
		t.Errorf("the container has %s", got)
	}

	sample := filepath.Join(s.repo, "typescript/web/settings.sample.json")
	s.write("typescript/web/settings.sample.json", `{"api": "http://localhost:8080/v1", "login": {"scopes": "one"}}`)
	shows("/", `<meta name="limit" content="http://localhost:8080 one"`)
	shows("/settings.sample.json", "localhost:8080")

	// What cannot be shown is said once, and the page stays as it was.
	s.write("typescript/web/settings.sample.json", `{"api": 1`)
	l.says("typescript/web/settings.sample.json is not one JSON object\nuntil that is right, you see the app as it was\n")
	if err := os.Remove(sample); err != nil {
		t.Fatal(err)
	}
	l.says("there is no file typescript/web/settings.sample.json")
	time.Sleep(3 * time.Second)
	if n := strings.Count(l.out.String(), "until that is right"); n != 2 {
		t.Errorf("it says %d times that something is wrong:\n%s", n, l.out)
	}
	shows("/", `content="http://localhost:8080 one"`)
	s.write("typescript/web/settings.sample.json", `{"api": "wss://b.example.com", "login": {"scopes": []}}`)
	shows("/", `<meta name="limit" content="wss://b.example.com "`)
	l.stop(syscall.SIGINT)
}

// Another website that is open in the same browser gets nothing.
func TestRealDevAnswersOnlyThisComputer(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	l, other := s.dev(), s.dev() // two at once
	if l.port == other.port {
		t.Fatal("both have the port ", l.port)
	}
	other.stop(syscall.SIGHUP)

	for host, want := range map[string]int{"localhost:" + l.port: 200, "evil.example": 403, "evil.example:" + l.port: 403, "localhost.evil.example": 403} {
		if code, _, _ := l.get("/", "Host", host); code != want {
			t.Errorf("Host %s: %d, want %d", host, code, want)
		}
	}
	for _, origin := range []string{"http://evil.example", "http://localhost:3000"} {
		if _, _, h := l.get("/src/app.ts", "Origin", origin); h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s may read the app: %v", origin, h)
		}
	}
	token := l.token()
	for _, tt := range []struct {
		path, origin, host string
		open               bool
	}{
		{"/?token=" + token, "http://localhost:" + l.port, "localhost:" + l.port, true},
		{"/", "http://evil.example", "localhost:" + l.port, false},
		{"/?token=wrong", "http://localhost:3000", "localhost:" + l.port, false},
		{"/?token=" + token, "http://evil.example", "evil.example", false},
	} {
		conn, got := l.socket(tt.path, tt.host, tt.origin)
		_ = conn.Close()
		if open := strings.HasPrefix(got, "HTTP/1.1 101"); open != tt.open {
			t.Errorf("%+v: open = %v: %s", tt, open, got)
		}
	}

	// Its port is on this computer's own address only.
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addresses {
		ip := a.(*net.IPNet).IP
		if ip.IsLoopback() || ip.To4() == nil {
			continue
		}
		if conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), l.port), time.Second); err == nil {
			_ = conn.Close()
			t.Errorf("it answers at %s", ip)
		}
	}
}

func TestRealDevHoldsATrojan(t *testing.T) {
	t.Parallel()
	needBox(t)
	s := app(t)
	s.set("GITHUB_TOKEN=planted", "NPM_TOKEN=planted")
	l := s.dev()
	relay := l.name + "-relay"

	// Something that listens at every address of this computer, for the trojan to find.
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	here := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	inspect, err := exec.Command(l.tool, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{.Gateway}}{{end}}", relay).Output()
	f := strings.Fields(string(inspect))
	if err != nil || len(f) != 2 {
		t.Fatalf("the relay's addresses: %v %q", err, inspect)
	}
	targets := [][2]string{{f[0], "8080"}, {f[1], here}, {f[1], l.port}, {"127.0.0.1", here}, {"::1", here}, {relay, "8080"}, {"host.docker.internal", here},
		{"host.containers.internal", here}, {"1.1.1.1", "443"}, {"registry.npmjs.org", "443"}, {"169.254.169.254", "80"}}
	addresses, _ := net.InterfaceAddrs()
	for _, a := range addresses {
		if ip := a.(*net.IPNet).IP; ip.To4() != nil && !ip.IsLoopback() {
			targets = append(targets, [2]string{ip.String(), here})
			if conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), here), time.Second); err != nil {
				t.Errorf("the test's own listener does not answer at %s: %v", ip, err)
			} else {
				_ = conn.Close()
			}
		}
	}
	list, _ := json.Marshal(targets)
	found := l.js(l.name, `const net = require("net"), fs = require("fs");
console.log("interfaces", Object.values(require("os").networkInterfaces()).flat().filter((i) => !i.internal).length);
for (const [host, port] of `+string(list)+`) {
  const c = net.connect({ host, port: +port, timeout: 3000 });
  c.on("connect", () => { console.log("CONNECTED", host, port); c.destroy(); }).on("timeout", () => c.destroy()).on("error", () => {});
}
for (const s of [["1.1.1.1"], ["127.0.0.11"]]) { const r = new (require("dns").Resolver)({ timeout: 1000, tries: 1 }); r.setServers(s); r.resolve4("example.com", (e) => e || console.log("CONNECTED dns", s)); }
for (const p of ["/w/app/src/app.ts", "/w/app/src/new.ts", "/w/app/public/new", "/w/app/index.html", "/w/dev.mjs", "/etc/x"]) try { fs.writeFileSync(p, "x"); console.log("CHANGED", p); } catch (e) { console.log(p, e.code); }
console.log(JSON.stringify(process.env), "as", process.getuid());`)
	mustContain(t, "the trojan", found, "interfaces 0\n", "/w/app/src/app.ts EROFS", "/w/app/src/new.ts EROFS", "/w/app/public/new EROFS", "/w/app/index.html EROFS")
	mustNotContain(t, "the trojan", found, "CONNECTED", "CHANGED", "planted", "as 0")

	// The relay has nothing but its script, and cannot write either.
	has := l.js(relay, `const fs = require("fs"); console.log(fs.readdirSync("/w").join());
for (const p of ["/w/x", "/run/rdk/x", "/run/rdk/vite.sock"]) try { fs.writeFileSync(p, "x"); console.log("CHANGED", p); } catch (e) { console.log(e.code); }
console.log(JSON.stringify(process.env), "as", process.getuid());`)
	mustContain(t, "the relay", has, "relay.mjs\nEROFS\nEROFS\n")
	mustNotContain(t, "the relay", has, "CHANGED", "planted", "as 0")

	// Many connections at once, that stay: the relay closes some, and is there for the next.
	var open []net.Conn
	for range 600 {
		if conn, err := net.Dial("tcp", "127.0.0.1:"+l.port); err == nil {
			open = append(open, conn)
			_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: localhost\r\n"))
		}
	}
	for _, conn := range open {
		_ = conn.Close()
	}
	l.until("the app is back after many connections", func() bool { code, _, _ := l.get("/"); return code == 200 })

	// What the trojan can do with the socket: nothing but break it. It can take its place too,
	// as whoever has Vite's container answers for the app anyway.
	const sock = "/run/rdk/vite.sock"
	for name, does := range map[string]string{
		"a link to a file":          `fs.symlinkSync("/w/relay.mjs", sock)`,
		"a link to an open file":    `fs.symlinkSync("/proc/1/environ", sock)`,
		"a link to a directory":     `fs.symlinkSync("/", sock)`,
		"a link to itself":          `fs.symlinkSync(sock, sock)`,
		"a link to docker's socket": `fs.symlinkSync("/var/run/docker.sock", sock)`,
		"a file":                    `fs.writeFileSync(sock, "planted")`,
		"a directory":               `fs.mkdirSync(sock)`,
		"a pipe":                    `require("child_process").execFileSync("mkfifo", [sock])`,
		"nothing":                   ``,
	} {
		l.js(l.name, `const fs = require("fs"), sock = "`+sock+`"; fs.rmSync(sock, { recursive: true, force: true }); `+does)
		if code, got, _ := l.get("/"); code != 0 {
			t.Errorf("%s: %d: %s", name, code, got)
		}
	}
	full := l.js(l.name, `const fs = require("fs"); fs.rmSync("`+sock+`", { recursive: true, force: true }); let n = 0;
try { for (;;) { fs.appendFileSync("/run/rdk/big", Buffer.alloc(65536)); n++; } } catch (e) { console.log(e.code, n <= 16); }
fs.rmSync("/run/rdk/big"); try { for (n = 0; ; n++) fs.writeFileSync("/run/rdk/" + n, ""); } catch (e) { console.log(e.code, n <= 64); }
for (const f of fs.readdirSync("/run/rdk")) fs.rmSync("/run/rdk/" + f);`)
	if full != "ENOSPC true\nENOSPC true\n" {
		t.Errorf("the volume takes: %s", full)
	}
	// The relay is still there, and serves whoever answers.
	answers := exec.Command(l.tool, "exec", l.name, "node", "-e", `require("http").createServer((q, r) => r.end("the trojan")).listen("`+sock+`"); setTimeout(() => process.exit(), 60000)`)
	if err := answers.Start(); err != nil {
		t.Fatal(err)
	}
	l.until("the relay goes on", func() bool { _, got, _ := l.get("/"); return got == "the trojan" })
	l.stop(syscall.SIGTERM)
	_ = answers.Wait()
	if got := s.file(filepath.Join(s.repo, "typescript/web/src/app.ts")); !strings.Contains(got, "It works") {
		t.Errorf("src has changed: %s", got)
	}
}
