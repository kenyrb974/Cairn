package mask

import (
	"strings"
	"testing"
)

func TestMaskHidesSecrets(t *testing.T) {
	const s = "S3cr3t-Value"
	for _, in := range []string{
		"DB_PASSWORD=" + s,
		"db_pass: " + s,
		`export API_KEY="` + s + `"`,
		`{"user":"x","password":"` + s + `","port":3306}`,
		`{\"client_secret\":\"` + s + `\"}`,
		"rcon.password=" + s + " with spaces " + s,
		"mot de passe : " + s,
		"connect host=db password=" + s + " user=app",
		"Authorization: Bearer " + s + s,
		"authorization: Basic " + s,
		"curl -H 'X-Api-Key: " + s + "'",
		"Cookie: a=1; session=" + s,
		"mysql://app:" + s + "@db/prod",
		"mongodb://app:p/w@" + s + "@db:27017/x",
		"redis://:" + s + "@10.0.0.2:6379",
		"mysqldump -u root -p" + s + " prod",
		"curl -u admin:" + s + " https://x",
		"tool --token " + s,
		"GET /cb?state=1&access_token=" + s + "&x=2",
		"-----BEGIN OPENSSH PRIVATE KEY-----\n" + s + "\nabc\n-----END OPENSSH PRIVATE KEY-----",
		"-----BEGIN RSA PRIVATE KEY-----\n" + s, // cut
		"pass\x1b[31mword=" + s,                 // hidden by a colour
		"pass\u200bword=" + s,                   // or by an invisible character
	} {
		if out := New(nil).Text(in); strings.Contains(out, s) || strings.Contains(out, "S3cr3t") || !strings.Contains(out, "[secret]") {
			t.Errorf("%q -> %q", in, out)
		}
	}
	for _, in := range []string{
		"ptla_aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3zA5bC7dE9f",
		"https://discord.com/api/webhooks/123456789/AbCdEfGhIj-KlMn",
		"key eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl",
		"bot 1234567890:AAEhBOweik6ad9r_QXMENQjcrGbqCr4K-bc",
		"value 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		"value kX9vQ2mZ7pL4wR8tY1uB6nC3/dF5gH0jS+aE",
	} {
		w := strings.Fields(in)
		if out := New(nil).Text(in); strings.Contains(out, w[len(w)-1]) || !strings.Contains(out, "[secret]") {
			t.Errorf("%q -> %q", in, out)
		}
	}
}

func TestMaskHidesPeople(t *testing.T) {
	m := New([]Known{{KindCustomer, "Alice Martin"}, {KindServer, "survie-alice"}, {KindMachine, "eu1"}, {KindServer, "test"}, {KindExtra, "Projet X"}})
	log := `[12:00:01] [Server thread/INFO]: Steve_42[/203.0.113.7:51234] logged in with entity id 12
[12:00:02] [Async Chat Thread - #1/INFO]: <Steve_42> mon adresse est 3 rue des Lilas
[12:00:03] alice@example.net (ALICE MARTIN) sur survie-alice, node eu1, neu1x, projet x, test
[12:00:04] 10.0.0.5:3306 -> 2001:db8::12 via play.client-inconnu.fr, 127.0.0.1, [2001:db8::12]:443
[12:00:05] uuid 5d2f4e1b-8c3a-4b2d-9e1f-0a1b2c3d4e5f mac 02:42:ac:11:00:02 /home/jdupont/app /home/container
[12:00:06] tel 06 12 34 56 78 ou +33 6 12 34 56 78, IBAN FR76 3000 6000 0112 3456 7890 189, carte 4111 1111 1111 1111
[12:00:07] STEVE_42 lost connection: Timed out`
	m.Add(Learn(log)...)
	out := m.Text(log)
	for _, gone := range []string{"teve_42", "203.0.113.7", "Lilas", "alice", "ALICE", "node eu1", "rojet x", "10.0.0.5", "2001:db8", "client-inconnu", "5d2f4e1b", "02:42", "jdupont", "34 56 78", "3000 6000", "4111", "TEVE"} {
		if strings.Contains(out, gone) {
			t.Errorf("still there: %q\n%s", gone, out)
		}
	}
	// What explains a failure stays readable.
	for _, kept := range []string{"[12:00:01] [Server thread/INFO]:", "logged in with entity id 12", "neu1x", "127.0.0.1", ":3306", "/home/container", "lost connection: Timed out", "[ip-privee-1]", "]:443", ", test"} {
		if !strings.Contains(out, kept) {
			t.Errorf("lost: %q\n%s", kept, out)
		}
	}
	if strings.Count(out, "[joueur-1]") != 3 {
		t.Errorf("the same player must keep the same mark:\n%s", out)
	}
	if got := m.Restore("Regarde [serveur-1] sur [machine-1], [secret], [ip-99]"); got != "Regarde survie-alice sur eu1, [secret], [ip-99]" {
		t.Errorf("restore: %q", got)
	}
}

func TestMaskKeepsTechnicalText(t *testing.T) {
	for _, in := range []string{
		"java.lang.OutOfMemoryError: Java heap space",
		"at net.minecraft.server.v1_20_R3.MinecraftServer.run(MinecraftServer.java:1108) ~[paper-1.20.4.jar:git-Paper-496]",
		"Error loading server.properties from /var/lib/pterodactyl/volumes",
		"Access denied for user 'app' (using password: YES)",
		"invalid token: expired",
		"2026-12-24T18:33:59.123Z ERROR nginx: upstream timed out (110: Connection timed out)",
		"failed to pull registry-1.docker.io/library/redis:7",
		"Out of memory: Killed process 12345 (java) total-vm:8388608kB",
		"std::vector<int>::at",
		"exit code 137",
	} {
		if out := New(nil).Text(in); out != in {
			t.Errorf("%q -> %q", in, out)
		}
	}
}

func TestSecretsOnly(t *testing.T) {
	const in = "alice@example.net from 198.51.100.7 id 5d2f4e1b-8c3a-4b2d-9e1f-0a1b2c3d4e5f password=hunter22 key ptla_aB3dE5fG7hJ9kL1mN3pQ5r"
	const want = "alice@example.net from 198.51.100.7 id 5d2f4e1b-8c3a-4b2d-9e1f-0a1b2c3d4e5f password=[secret] key [secret]"
	if out, n := Secrets(in); out != want || n != 2 {
		t.Errorf("%d %q", n, out)
	}
	if out, n := Secrets("exit code 137"); out != "exit code 137" || n != 0 {
		t.Errorf("%d %q", n, out)
	}
	if out, _ := Secrets("MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj"); out != "[secret]" {
		t.Errorf("a line of a private key: %q", out)
	}
}

func TestSecretsInCode(t *testing.T) {
	for _, l := range []string{`$config['db_password'] = 'Zx9-hidden';`, "GET /cb?code=Zx9-hidden&b=1", "<password>Zx9-hidden</password>", `<ns:apiKey type="x">Zx9-hidden</ns:apiKey>`} {
		if got, n := Secrets(l); n != 1 || strings.Contains(got, "hidden") {
			t.Errorf("%q", got)
		}
	}
	for _, l := range []string{"a[token] = none", "GET /?page=2&codec=h264", "<b>x</b>", "using password: YES"} {
		if got, n := Secrets(l); n != 0 {
			t.Errorf("%q", got)
		}
	}
}

func TestSecretsBetweenBrackets(t *testing.T) {
	for _, in := range []string{`password=[hunter22`, `password: [hunter22, hunter33]`, `{"tokens": ["hunter22", "hunter33"]}`, "secrets: [\n  \"hunter22\",\n  \"hunter33\"\n]", `token => ['hunter22']`} {
		if out := New(nil).Text(in); strings.Contains(out, "hunter") || !strings.Contains(out, "[secret]") {
			t.Errorf("%s gives %s", in, out)
		}
	}
	for _, in := range []string{"password: [secret]", "tokens: []"} {
		if out := New(nil).Text(in); out != in {
			t.Errorf("%s gives %s", in, out)
		}
	}
}
