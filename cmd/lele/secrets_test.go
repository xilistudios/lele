package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/keyring"
)

const secretsTestConfig = `{"keyring":{"enabled":true,"backend":"file"}}`

func newSecretsTestEnv(t *testing.T) string {
	t.Helper()
	leleDir := filepath.Join(t.TempDir(), "lele")
	if err := os.MkdirAll(leleDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", leleDir, err)
	}
	t.Setenv("LELE_CONFIG_DIR", leleDir)
	writeSecretsTestConfig(t, leleDir, secretsTestConfig)
	return leleDir
}

func writeSecretsTestConfig(t *testing.T, leleDir, content string) {
	t.Helper()
	path := filepath.Join(leleDir, "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func runSecretsTest(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var buf bytes.Buffer
	code := runSecrets(&buf, args)
	return buf.String(), code
}

func mustRunSecrets(t *testing.T, args ...string) string {
	t.Helper()
	out, code := runSecretsTest(t, args...)
	if code != 0 {
		t.Fatalf("runSecrets(%v) code = %d, want 0; output: %s", args, code, out)
	}
	return out
}

func runSecretsStderr(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var stdout bytes.Buffer
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	old := os.Stderr
	os.Stderr = w
	code := runSecrets(&stdout, args)
	w.Close()
	os.Stderr = old
	var stderr bytes.Buffer
	if _, err := io.Copy(&stderr, r); err != nil {
		t.Fatalf("read stderr: %v", err)
	}
	r.Close()
	return stdout.String(), stderr.String(), code
}

func withSecretsStdin(t *testing.T, content string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	if _, err := io.WriteString(w, content); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	w.Close()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		r.Close()
	})
}

func assertSecretMasked(t *testing.T, output, value string) {
	t.Helper()
	if strings.Contains(output, value) {
		t.Fatalf("output exposes the whole secret value: %q", output)
	}
	if len(value) <= 8 {
		for _, visible := range []string{value[:4], value[len(value)-4:]} {
			if strings.Contains(output, visible) {
				t.Fatalf("output exposes %q of a %d-byte secret: %q", visible, len(value), output)
			}
		}
		return
	}
	if hidden := value[4 : len(value)-4]; hidden != "" && strings.Contains(output, hidden) {
		t.Fatalf("output exposes the hidden interior %q of the secret: %q", hidden, output)
	}
}

func TestSecretsSetListShowGet_RoundTrip(t *testing.T) {
	newSecretsTestEnv(t)
	value := "sk-test-1234567890abcdef"

	if out := mustRunSecrets(t, "set", "openai.api_key", "--value", value, "--description", "OpenAI API key"); !strings.Contains(out, "✓ stored secret openai.api_key") {
		t.Fatalf("set output = %q, want a stored confirmation", out)
	}

	list := mustRunSecrets(t, "list")
	if !strings.Contains(list, "openai.api_key") {
		t.Fatalf("list output = %q, want the stored name", list)
	}
	if strings.Contains(list, value) {
		t.Fatalf("list leaks the secret value: %q", list)
	}

	show := mustRunSecrets(t, "show", "openai.api_key")
	if !strings.Contains(show, "OpenAI API key") {
		t.Errorf("show output = %q, want the description", show)
	}
	assertSecretMasked(t, show, value)

	if got := mustRunSecrets(t, "get", "openai.api_key"); got != value+"\n" {
		t.Errorf("get output = %q, want %q", got, value+"\n")
	}
}

func TestSecretsShow_ShortValueIsFullyMasked(t *testing.T) {
	newSecretsTestEnv(t)
	mustRunSecrets(t, "set", "short", "--value", "abc")

	show := mustRunSecrets(t, "show", "short")
	if !strings.Contains(show, "***") {
		t.Errorf("show output = %q, want a fully masked short value", show)
	}
	if strings.Contains(show, "abc") {
		t.Errorf("show leaks a short secret value: %q", show)
	}
}

func TestSecretsShow_EightByteValueIsNotExposed(t *testing.T) {
	newSecretsTestEnv(t)
	value := "aB3dE6gH"
	mustRunSecrets(t, "set", "boundary", "--value", value)

	show := mustRunSecrets(t, "show", "boundary")
	assertSecretMasked(t, show, value)

	out := mustRunSecrets(t, "show", "boundary", "--json")
	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("show --json is not a JSON object: %v\n%s", err, out)
	}
	masked, ok := doc["value_masked"].(string)
	if !ok {
		t.Fatalf("show --json value_masked = %v, want a string", doc["value_masked"])
	}
	assertSecretMasked(t, masked, value)
}

func TestSecretsSet_ReadsValueFromStdin(t *testing.T) {
	newSecretsTestEnv(t)

	withSecretsStdin(t, "line one\nline two\r\n")
	mustRunSecrets(t, "set", "piped", "--stdin")
	if got := mustRunSecrets(t, "get", "piped"); got != "line one\nline two\n" {
		t.Errorf("get = %q, want the interior newline kept and one trailing newline stripped", got)
	}

	withSecretsStdin(t, "double\n\n")
	mustRunSecrets(t, "set", "double", "--stdin")
	if got := mustRunSecrets(t, "get", "double"); got != "double\n\n" {
		t.Errorf("get = %q, want exactly one trailing newline stripped", got)
	}
}

func TestSecretsUpsertAndUpdate(t *testing.T) {
	newSecretsTestEnv(t)
	mustRunSecrets(t, "set", "token", "--value", "first-value-0001", "--description", "first")
	mustRunSecrets(t, "set", "token", "--value", "second-value-0002")
	if got := mustRunSecrets(t, "get", "token"); got != "second-value-0002\n" {
		t.Errorf("get after upsert = %q, want the replacement value", got)
	}

	out := mustRunSecrets(t, "update", "token", "--description", "second description")
	if !strings.Contains(out, "✓ updated secret token") {
		t.Errorf("update output = %q, want an updated confirmation", out)
	}
	if got := mustRunSecrets(t, "get", "token"); got != "second-value-0002\n" {
		t.Errorf("get after update = %q, want the stored value kept", got)
	}
	show := mustRunSecrets(t, "show", "token")
	if !strings.Contains(show, "second description") {
		t.Errorf("show after update = %q, want the new description", show)
	}

	out, code := runSecretsTest(t, "update", "missing", "--description", "nope")
	if code != 1 {
		t.Errorf("update on a missing secret code = %d, want 1", code)
	}
	if !strings.Contains(out, "secret not found: missing") {
		t.Errorf("update on a missing secret output = %q, want a not-found message", out)
	}
}

func TestSecretsUpdate_WithoutValueKeepsValue(t *testing.T) {
	newSecretsTestEnv(t)
	value := "kept-value-00042"
	mustRunSecrets(t, "set", "token", "--value", value)

	withSecretsStdin(t, "must-not-be-read\n")
	mustRunSecrets(t, "update", "token", "--description", "no value flag")

	if got := mustRunSecrets(t, "get", "token"); got != value+"\n" {
		t.Errorf("get after value-less update = %q, want %q", got, value+"\n")
	}
}

func TestSecretsSet_RejectsEmptyValue(t *testing.T) {
	newSecretsTestEnv(t)
	out, code := runSecretsTest(t, "set", "token", "--value", "")
	if code != 1 {
		t.Errorf("set with an empty value code = %d, want 1", code)
	}
	if !strings.Contains(out, "value must not be empty") {
		t.Errorf("set with an empty value output = %q, want an empty-value error", out)
	}
}

func TestSecretsSet_WithoutValueOutsideTerminal(t *testing.T) {
	newSecretsTestEnv(t)
	withSecretsStdin(t, "")

	out, code := runSecretsTest(t, "set", "token")
	if code != 1 {
		t.Errorf("set without a value code = %d, want 1", code)
	}
	if !strings.Contains(out, "no value: pass --value, --stdin, or run in a terminal") {
		t.Errorf("set without a value output = %q, want the no-value guidance", out)
	}

	if list := mustRunSecrets(t, "list"); strings.Contains(list, "token") {
		t.Errorf("list after a failed set = %q, want no stored secret", list)
	}
}

func TestSecretsRemove(t *testing.T) {
	newSecretsTestEnv(t)
	mustRunSecrets(t, "set", "ephemeral", "--value", "value-for-removal-0001")

	out := mustRunSecrets(t, "remove", "ephemeral")
	if !strings.Contains(out, "✓ deleted secret ephemeral") {
		t.Errorf("remove output = %q, want a deleted confirmation", out)
	}
	if _, _, code := runSecretsStderr(t, "get", "ephemeral"); code != 1 {
		t.Errorf("get after remove code = %d, want 1", code)
	}

	out, code := runSecretsTest(t, "remove", "ephemeral")
	if code != 1 {
		t.Errorf("remove on a missing secret code = %d, want 1", code)
	}
	if !strings.Contains(out, "secret not found: ephemeral") {
		t.Errorf("remove on a missing secret output = %q, want a not-found message", out)
	}
}

func TestSecretsRemove_Aliases(t *testing.T) {
	newSecretsTestEnv(t)
	for _, alias := range []string{"rm", "delete"} {
		name := "alias." + alias
		mustRunSecrets(t, "set", name, "--value", "alias-value-00003")
		if out := mustRunSecrets(t, alias, name); !strings.Contains(out, "✓ deleted secret "+name) {
			t.Errorf("%s output = %q, want a deleted confirmation", alias, out)
		}
		if _, _, code := runSecretsStderr(t, "get", name); code != 1 {
			t.Errorf("get after %s code = %d, want 1", alias, code)
		}
	}
}

func TestSecretsDisabledKeyring(t *testing.T) {
	leleDir := newSecretsTestEnv(t)
	writeSecretsTestConfig(t, leleDir, `{"keyring":{"enabled":false,"backend":"file"}}`)

	cases := [][]string{
		{"list"},
		{"status"},
		{"show", "any"},
		{"set", "any", "--value", "v"},
		{"update", "any", "--description", "d"},
		{"remove", "any"},
	}
	for _, args := range cases {
		out, code := runSecretsTest(t, args...)
		if code != 1 {
			t.Errorf("runSecrets(%v) code = %d, want 1", args, code)
		}
		if !strings.Contains(out, "disabled") {
			t.Errorf("runSecrets(%v) output = %q, want a disabled keyring message", args, out)
		}
	}

	_, stderr, code := runSecretsStderr(t, "get", "any")
	if code != 1 {
		t.Errorf("runSecrets(get) code = %d, want 1", code)
	}
	if !strings.Contains(stderr, "disabled") {
		t.Errorf("runSecrets(get) stderr = %q, want a disabled keyring message", stderr)
	}
}

func TestSecretsListJSON_OmitsValue(t *testing.T) {
	newSecretsTestEnv(t)
	value := "json-secret-value-13579"
	mustRunSecrets(t, "set", "api.token", "--value", value, "--description", "API token", "--tag", "llm", "--tag", "prod", "--scope", "coder")

	out := mustRunSecrets(t, "list", "--json")
	if strings.Contains(out, value) {
		t.Fatalf("list --json leaks the secret value: %q", out)
	}

	var metas []keyring.SecretMeta
	if err := json.Unmarshal([]byte(out), &metas); err != nil {
		t.Fatalf("list --json is not a []SecretMeta document: %v\n%s", err, out)
	}
	if len(metas) != 1 {
		t.Fatalf("list --json returned %d secrets, want 1", len(metas))
	}
	if metas[0].Name != "api.token" {
		t.Errorf("list --json name = %q, want %q", metas[0].Name, "api.token")
	}
	if metas[0].Description != "API token" {
		t.Errorf("list --json description = %q, want %q", metas[0].Description, "API token")
	}
	if !reflect.DeepEqual(metas[0].Tags, []string{"llm", "prod"}) {
		t.Errorf("list --json tags = %v, want [llm prod]", metas[0].Tags)
	}
	if !reflect.DeepEqual(metas[0].Scope, []string{"coder"}) {
		t.Errorf("list --json scope = %v, want [coder]", metas[0].Scope)
	}

	empty := mustRunSecrets(t, "list", "--json", "no-such-query")
	var none []keyring.SecretMeta
	if err := json.Unmarshal([]byte(empty), &none); err != nil {
		t.Fatalf("list --json without matches is not valid JSON: %v\n%s", err, empty)
	}
	if len(none) != 0 {
		t.Errorf("list --json without matches returned %d secrets, want 0", len(none))
	}
}

func TestSecretsShowJSON_CarriesMaskedValueOnly(t *testing.T) {
	newSecretsTestEnv(t)
	value := "show-json-value-24680"
	mustRunSecrets(t, "set", "api.token", "--value", value, "--description", "API token", "--tag", "llm")

	out := mustRunSecrets(t, "show", "api.token", "--json")
	if strings.Contains(out, value) {
		t.Fatalf("show --json leaks the secret value: %q", out)
	}

	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("show --json is not a JSON object: %v\n%s", err, out)
	}
	if doc["name"] != "api.token" {
		t.Errorf("show --json name = %v, want %q", doc["name"], "api.token")
	}
	masked, ok := doc["value_masked"].(string)
	if !ok || masked == "" {
		t.Fatalf("show --json value_masked = %v, want a non-empty mask", doc["value_masked"])
	}
	assertSecretMasked(t, masked, value)
	if _, ok := doc["value"]; ok {
		t.Errorf("show --json exposes a raw value field: %v", doc)
	}
}

func TestSecretsSet_ValueAndStdinConflict(t *testing.T) {
	newSecretsTestEnv(t)
	withSecretsStdin(t, "from-stdin\n")

	out, code := runSecretsTest(t, "set", "token", "--value", "from-flag", "--stdin")
	if code != 1 {
		t.Fatalf("conflicting flags code = %d, want 1", code)
	}
	if !strings.Contains(out, "mutually exclusive") {
		t.Errorf("conflicting flags output = %q, want a mutual-exclusion error", out)
	}
	if !strings.Contains(out, "Usage: lele secrets set") {
		t.Errorf("conflicting flags output = %q, want the set usage line", out)
	}
	if list := mustRunSecrets(t, "list"); strings.Contains(list, "token") {
		t.Errorf("list after a usage error = %q, want no stored secret", list)
	}
}

func TestSecretsUnknownCommandAndNoArgs(t *testing.T) {
	newSecretsTestEnv(t)

	out, code := runSecretsTest(t, "bogus")
	if code != 1 {
		t.Errorf("unknown subcommand code = %d, want 1", code)
	}
	if !strings.Contains(out, "Unknown secrets command: bogus") {
		t.Errorf("unknown subcommand output = %q, want the unknown-command line", out)
	}
	if !strings.Contains(out, "lele secrets get <name>") {
		t.Errorf("unknown subcommand output = %q, want the help text", out)
	}

	out, code = runSecretsTest(t)
	if code != 0 {
		t.Errorf("no args code = %d, want 0", code)
	}
	if !strings.Contains(out, "lele secrets get <name>") {
		t.Errorf("no args output = %q, want the help text", out)
	}
}

func TestSecretsTagsAndScope(t *testing.T) {
	newSecretsTestEnv(t)
	mustRunSecrets(t, "set", "scoped.token", "--value", "scoped-value-24680", "--tag", "llm", "--tag", "prod", "--scope", "coder", "--scope", "analyst")
	mustRunSecrets(t, "set", "open.token", "--value", "open-value-13579")

	show := mustRunSecrets(t, "show", "scoped.token")
	if !strings.Contains(show, "llm, prod") {
		t.Errorf("show output = %q, want both tags", show)
	}
	if !strings.Contains(show, "coder, analyst") {
		t.Errorf("show output = %q, want both scoped agent ids", show)
	}
	if strings.Contains(show, "all agents") {
		t.Errorf("show output = %q, want no all-agents label for a scoped secret", show)
	}

	list := mustRunSecrets(t, "list")
	if !strings.Contains(list, "coder, analyst") {
		t.Errorf("list output = %q, want the scoped agent ids", list)
	}
	if !strings.Contains(list, "llm, prod") {
		t.Errorf("list output = %q, want the tags", list)
	}

	openShow := mustRunSecrets(t, "show", "open.token")
	if !strings.Contains(openShow, "all agents") {
		t.Errorf("show output = %q, want the all-agents label for an unscoped secret", openShow)
	}
	openList := mustRunSecrets(t, "list", "open")
	if !strings.Contains(openList, "all agents") {
		t.Errorf("list output = %q, want the all-agents label for an unscoped secret", openList)
	}
}

func TestSecretsList_QueryFiltersAndEmptyMessages(t *testing.T) {
	newSecretsTestEnv(t)
	mustRunSecrets(t, "set", "openai.api_key", "--value", "first-value-0001")
	mustRunSecrets(t, "set", "github.token", "--value", "second-value-0002")

	out := mustRunSecrets(t, "list", "openai")
	if !strings.Contains(out, "openai.api_key") {
		t.Errorf("list openai = %q, want the matching secret", out)
	}
	if strings.Contains(out, "github.token") {
		t.Errorf("list openai = %q, want the non-matching secret filtered out", out)
	}

	if out := mustRunSecrets(t, "list", "nothing-matches"); !strings.Contains(out, "No secrets match nothing-matches.") {
		t.Errorf("list without matches = %q, want the no-match message", out)
	}

	newSecretsTestEnv(t)
	if out := mustRunSecrets(t, "list"); !strings.Contains(out, "No secrets stored.") {
		t.Errorf("list on an empty vault = %q, want the empty-vault message", out)
	}
}

func TestSecretsGetMissing_KeepsStdoutEmpty(t *testing.T) {
	newSecretsTestEnv(t)
	stdout, stderr, code := runSecretsStderr(t, "get", "nope")
	if code != 1 {
		t.Errorf("get on a missing secret code = %d, want 1", code)
	}
	if stdout != "" {
		t.Errorf("get on a missing secret wrote to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, "✗ secret not found: nope") {
		t.Errorf("get on a missing secret stderr = %q, want a not-found message", stderr)
	}
}

func TestSecretsStatus(t *testing.T) {
	newSecretsTestEnv(t)
	mustRunSecrets(t, "set", "one", "--value", "first-value-0001")
	mustRunSecrets(t, "set", "two", "--value", "second-value-0002")

	out := mustRunSecrets(t, "status")
	if !strings.Contains(out, "enabled: true") {
		t.Errorf("status output = %q, want the enabled line", out)
	}
	if !strings.Contains(out, "backend: file") {
		t.Errorf("status output = %q, want the backend line", out)
	}
	if !strings.Contains(out, "secrets: 2") {
		t.Errorf("status output = %q, want the secret count", out)
	}
}

func TestSecretsStatus_ReportsUnreadableVault(t *testing.T) {
	leleDir := newSecretsTestEnv(t)
	mustRunSecrets(t, "set", "one", "--value", "first-value-0001")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	svc := newKeyringService(cfg)
	if svc == nil {
		t.Fatal("keyring service is nil")
	}
	if err := svc.EnsureOpen(); err != nil {
		t.Fatalf("EnsureOpen: %v", err)
	}

	vaultPath := filepath.Join(leleDir, "keyring.enc")
	if err := os.WriteFile(vaultPath, []byte(strings.Repeat("x", 512)), 0o600); err != nil {
		t.Fatalf("corrupt vault: %v", err)
	}

	var buf bytes.Buffer
	if code := secretsStatus(&buf, svc); code != 1 {
		t.Fatalf("secretsStatus on an unreadable vault code = %d, want 1; output: %s", code, buf.String())
	}
	if strings.Contains(buf.String(), "secrets: 0") {
		t.Errorf("secretsStatus reported a zero count for an unreadable vault: %s", buf.String())
	}
}

func TestSecretsNamesAfterEndOfFlags(t *testing.T) {
	newSecretsTestEnv(t)
	if out := mustRunSecrets(t, "set", "--value", "dash-value-00001", "--", "-dash.name"); !strings.Contains(out, "✓ stored secret -dash.name") {
		t.Errorf("set output = %q, want a stored confirmation", out)
	}
	if got := mustRunSecrets(t, "get", "--", "-dash.name"); got != "dash-value-00001\n" {
		t.Errorf("get output = %q, want the stored value", got)
	}
	if out := mustRunSecrets(t, "remove", "--", "-dash.name"); !strings.Contains(out, "✓ deleted secret -dash.name") {
		t.Errorf("remove output = %q, want a deleted confirmation", out)
	}
}
