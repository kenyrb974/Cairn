package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
)

// TestWindowsService installs the agent with its script, waits for a report,
// installs it again and removes it. It changes the machine, so it only runs
// where asked: CAIRN_TEST_SERVICE=1, as administrator.
func TestWindowsService(t *testing.T) {
	if os.Getenv("CAIRN_TEST_SERVICE") == "" {
		t.Skip("set CAIRN_TEST_SERVICE=1 to install a service on this machine for a moment")
	}
	const token = "cairna_test"
	reports := make(chan agent.Report, 10)
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got agent.Report
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != agent.Path || json.NewDecoder(r.Body).Decode(&got) != nil {
			t.Errorf("%s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reports <- got
		w.WriteHeader(http.StatusNoContent)
	}))
	defer console.Close()

	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	script, tokenFile, exe := write("agent.ps1", agent.WindowsSetup), write("token", token+"\r\n"), filepath.Join(dir, "cairn.exe")
	shell := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("powershell", append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	if out, err := exec.Command("go", "build", "-o", exe, "github.com/kenyrb974/cairn/cmd/cairn").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command(exe, "agent", "-unit").Output(); err != nil || string(out) != agent.WindowsSetup {
		t.Errorf("-unit: %v", err)
	}
	messages := func() string {
		return shell("-Command", "Get-EventLog Application -Source CairnAgent -Newest 5 | Format-List Message, ReplacementStrings")
	}
	wait := func() {
		t.Helper()
		select {
		case r := <-reports:
			if r.MemTotal == 0 || r.CPU == nil || len(r.Disks) == 0 || r.Disks[0].Mount != "/" {
				t.Errorf("read by the service: %+v", r)
			}
		case <-time.After(45 * time.Second):
			t.Fatalf("no report\n%s\n%s", messages(), shell("-Command", "sc.exe qc CairnAgent; sc.exe queryex CairnAgent"))
		}
	}

	defer func() {
		t.Log(shell("-File", script, "-Remove"))
		if out := shell("-Command", "(Get-Service CairnAgent -ErrorAction SilentlyContinue | Measure-Object).Count; Test-Path \"$env:ProgramFiles\\Cairn Agent\""); strings.Join(strings.Fields(out), " ") != "0 False" {
			t.Errorf("left behind: %s", out)
		}
	}()
	t.Log(shell("-File", script, "-Url", console.URL, "-TokenFile", tokenFile, "-Program", exe))
	wait()

	folder := filepath.Join(os.Getenv("ProgramFiles"), "Cairn Agent")
	rights := shell("-Command", "[IO.File]::GetAccessControl('"+filepath.Join(folder, "token")+"').Access | ForEach-Object { \"$($_.IdentityReference)=$($_.FileSystemRights)\" }")
	t.Log(rights)
	if strings.Contains(rights, "Users") || strings.Contains(rights, "Everyone") || strings.Contains(rights, "LOCAL SERVICE") || !strings.Contains(rights, `NT SERVICE\CairnAgent=Read`) {
		t.Errorf("who reads the token: %s", rights)
	}
	if who := shell("-Command", "(Get-CimInstance Win32_Service -Filter \"Name='CairnAgent'\").StartName"); !strings.Contains(strings.ToUpper(strings.ReplaceAll(who, " ", "")), "LOCALSERVICE") {
		t.Errorf("runs as %s", who)
	}
	if m := messages(); !strings.Contains(m, "first report sent") {
		t.Errorf("event log: %s", m)
	}

	// Again, over the one that runs, without giving the token back.
	for len(reports) > 0 {
		<-reports
	}
	shell("-File", script, "-Url", console.URL, "-Program", exe)
	wait()
}
