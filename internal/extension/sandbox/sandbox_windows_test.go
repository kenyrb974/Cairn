package sandbox

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The test starts itself as the program in the container.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "hostile" {
		hostile(os.Args[2:])
		return
	}
	os.Exit(m.Run())
}

func hostile(args []string) {
	out := bufio.NewWriter(os.Stdout)
	say := func(what string, err error) { fmt.Fprintf(out, "%s: %v\n", what, err) }
	pids, addr := args[:len(args)-1], args[len(args)-1]
	for _, a := range pids {
		pid, _ := strconv.ParseUint(a, 10, 32)
		for name, right := range map[string]uint32{"look at": windows.PROCESS_QUERY_LIMITED_INFORMATION, "read memory of": windows.PROCESS_VM_READ, "end": windows.PROCESS_TERMINATE} {
			_, err := windows.OpenProcess(right, false, uint32(pid))
			say(name+" "+a, err)
		}
	}
	for _, dir := range []string{os.Getenv("LOCALAPPDATA"), os.Getenv("TEMP"), os.TempDir(), `C:\Users\Public`, `C:\ProgramData`, "."} {
		say("write in "+dir, os.WriteFile(filepath.Join(dir, "cairn-extension-test"), []byte("x"), 0o600))
	}
	_, err := net.DialTimeout("tcp", addr, 3*time.Second)
	say("dial "+addr, err)
	_, err = net.DialTimeout("tcp", "1.1.1.1:443", 3*time.Second)
	say("dial 1.1.1.1:443", err)
	_, err = net.LookupHost("example.com")
	say("lookup", err)
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.SET_VALUE)
	if err == nil {
		k.Close()
	}
	say("write in the registry", err)
	fmt.Fprintln(out, "end")
	out.Flush()
	io.Copy(io.Discard, os.Stdin) // stays until the test closes it
}

func TestContainer(t *testing.T) {
	if _, err := Check(); err != nil {
		if os.Getenv("CAIRN_TEST_SANDBOX") == "required" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	prog := filepath.Join(dir, "prog.exe")
	if err := os.WriteFile(prog, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	start := func(pids ...string) (*Process, string) {
		t.Helper()
		p, err := Start(Spec{Path: prog, Dir: dir, MemoryBytes: 256 << 20, Args: append(append([]string{"hostile"}, pids...), l.Addr().String())})
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		in := bufio.NewScanner(p.Stdout)
		for in.Scan() && in.Text() != "end" {
			text.WriteString(in.Text() + "\n")
		}
		return p, text.String()
	}
	stop := func(p *Process) {
		p.Stdin.Close()
		select {
		case <-p.Done():
		case <-time.After(20 * time.Second):
			t.Error("does not end")
			p.Kill()
			<-p.Done()
		}
	}
	me := strconv.Itoa(os.Getpid())
	first, _ := start(me)
	second, text := start(me, strconv.Itoa(first.Pid())) // the same extension, for another customer
	t.Log(text)
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 16 {
		errs, _ := io.ReadAll(io.LimitReader(second.Stderr, 4000))
		t.Errorf("%d tries: %s", len(lines), errs)
	}
	for _, line := range lines {
		if strings.HasSuffix(line, ": <nil>") {
			t.Error(line)
		}
	}
	stop(second)
	stop(first)
	if second.Err() != nil {
		t.Error(second.Err())
	}

	// Nothing is left on the machine.
	k, err := registry.OpenKey(registry.CURRENT_USER, containerMappings, registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, registry.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	sids, _ := k.ReadSubKeyNames(-1)
	for _, sid := range sids {
		sub, err := registry.OpenKey(k, sid, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := sub.GetStringValue("Moniker")
		sub.Close()
		if strings.HasPrefix(name, containerPrefix+me+".") {
			t.Errorf("%s is left", name)
		}
	}
}
