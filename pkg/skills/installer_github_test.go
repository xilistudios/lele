package skills

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type skillFetchRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *skillFetchRecorder) record(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = append(r.paths, path)
}

func (r *skillFetchRecorder) Paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.paths...)
}

func newSkillFetchServer(t *testing.T) *httptest.Server {
	t.Helper()

	srv, _ := newRecordingSkillFetchServer(t)
	return srv
}

func newRecordingSkillFetchServer(t *testing.T) (*httptest.Server, *skillFetchRecorder) {
	t.Helper()

	files := map[string]string{
		"/xilistudios/demo/main/SKILL.md":                         "# demo\n",
		"/xilistudios/demo/main/skills/memory/SKILL.md":           "# memory\n",
		"/xilistudios/demo/main/skills/memory/reference.md":       "# reference\n",
		"/xilistudios/demo/main/skills/../skills/memory/SKILL.md": "# traversal\n",
		"/catalog/index.json": `[
			{"name":"memory","repository":"xilistudios/demo/skills/memory","description":"memory skill","author":"xilistudios","tags":["memory"]},
			{"name":"minimal","repository":"xilistudios/demo/minimal","description":"no tags entry","author":"xilistudios"}
		]`,
	}

	recorder := &skillFetchRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.record(r.URL.Path)
		body, ok := files[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write %s: %v", r.URL.Path, err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, recorder
}

func newTestInstaller(t *testing.T, server *httptest.Server) *SkillInstaller {
	t.Helper()

	si := NewSkillInstaller(t.TempDir())
	si.rawBaseURL = server.URL
	si.catalogURL = server.URL + "/catalog/index.json"
	return si
}

func TestDefaultCatalogURLPointsAtAwesomeLele(t *testing.T) {
	if !strings.Contains(DefaultCatalogURL, "xilistudios/awesome-lele") {
		t.Fatalf("DefaultCatalogURL = %q, want the xilistudios/awesome-lele catalog", DefaultCatalogURL)
	}
	if strings.Contains(DefaultCatalogURL, "sipeed") {
		t.Fatalf("DefaultCatalogURL = %q still points at the renamed sipeed repository", DefaultCatalogURL)
	}
	if !strings.HasSuffix(DefaultCatalogURL, "/skills/index.json") {
		t.Fatalf("DefaultCatalogURL = %q, want the skills/index.json catalog", DefaultCatalogURL)
	}
}

func TestSkillInstallerCatalogURLFallsBackToDefault(t *testing.T) {
	si := NewSkillInstaller(t.TempDir())

	if got := si.CatalogURL(); got != DefaultCatalogURL {
		t.Fatalf("CatalogURL() = %q, want %q", got, DefaultCatalogURL)
	}

	si.WithCatalogURL("   ")
	if got := si.CatalogURL(); got != DefaultCatalogURL {
		t.Fatalf("CatalogURL() after blank override = %q, want %q", got, DefaultCatalogURL)
	}

	si.WithCatalogURL("https://example.test/skills.json")
	if got := si.CatalogURL(); got != "https://example.test/skills.json" {
		t.Fatalf("CatalogURL() after override = %q, want the configured URL", got)
	}
}

func TestListAvailableSkillsUsesConfiguredCatalog(t *testing.T) {
	server := newSkillFetchServer(t)
	si := newTestInstaller(t, server)

	available, err := si.ListAvailableSkills(context.Background())
	if err != nil {
		t.Fatalf("ListAvailableSkills() error = %v", err)
	}
	if len(available) != 2 {
		t.Fatalf("len(available) = %d, want 2", len(available))
	}
	if available[0].Name != "memory" || available[0].Repository != "xilistudios/demo/skills/memory" {
		t.Fatalf("available[0] = %+v, want the catalog entry", available[0])
	}
}

func TestListAvailableSkillsReturnsEmptyTagsArray(t *testing.T) {
	server := newSkillFetchServer(t)
	si := newTestInstaller(t, server)

	available, err := si.ListAvailableSkills(context.Background())
	if err != nil {
		t.Fatalf("ListAvailableSkills() error = %v", err)
	}

	var minimal AvailableSkill
	for _, skill := range available {
		if skill.Name == "minimal" {
			minimal = skill
		}
	}
	if minimal.Name != "minimal" {
		t.Fatal("catalog entry without tags was not returned")
	}
	if minimal.Tags == nil {
		t.Fatal("Tags is nil, want an empty slice so the API answers \"tags\": []")
	}

	encoded, err := json.Marshal(minimal)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if !strings.Contains(string(encoded), `"tags":[]`) {
		t.Fatalf("marshalled entry = %s, want \"tags\":[]", encoded)
	}
}

func TestInstallFromGitHubRepoRoot(t *testing.T) {
	server := newSkillFetchServer(t)
	si := newTestInstaller(t, server)

	if err := si.InstallFromGitHub(context.Background(), "xilistudios/demo"); err != nil {
		t.Fatalf("InstallFromGitHub() error = %v", err)
	}

	installed, err := os.ReadFile(filepath.Join(si.Workspace(), "skills", "demo", "SKILL.md"))
	if err != nil {
		t.Fatalf("read installed SKILL.md: %v", err)
	}
	if string(installed) != "# demo\n" {
		t.Fatalf("installed SKILL.md = %q, want the repository root skill", installed)
	}
}

func TestInstallFromGitHubSubpath(t *testing.T) {
	server := newSkillFetchServer(t)
	si := newTestInstaller(t, server)

	if err := si.InstallFromGitHub(context.Background(), "xilistudios/demo/skills/memory"); err != nil {
		t.Fatalf("InstallFromGitHub() error = %v", err)
	}

	installed, err := os.ReadFile(filepath.Join(si.Workspace(), "skills", "memory", "SKILL.md"))
	if err != nil {
		t.Fatalf("read installed SKILL.md: %v", err)
	}
	if string(installed) != "# memory\n" {
		t.Fatalf("installed SKILL.md = %q, want the subpath skill", installed)
	}
	if _, err := os.Stat(filepath.Join(si.Workspace(), "skills", "memory", "reference.md")); !os.IsNotExist(err) {
		t.Fatalf("extra skill files stat err = %v, want IsNotExist (only SKILL.md is copied)", err)
	}
}

func TestInstallFromGitHubAcceptsGitHubURL(t *testing.T) {
	server := newSkillFetchServer(t)
	si := newTestInstaller(t, server)

	if err := si.InstallFromGitHub(context.Background(), "https://github.com/xilistudios/demo/skills/memory/"); err != nil {
		t.Fatalf("InstallFromGitHub() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(si.Workspace(), "skills", "memory", "SKILL.md")); err != nil {
		t.Fatalf("stat installed SKILL.md: %v", err)
	}
}

func TestSkillFetchServerServesTheUnvalidatedTraversalPath(t *testing.T) {
	server, _ := newRecordingSkillFetchServer(t)

	url := server.URL + "/xilistudios/demo/main/skills/../skills/memory/SKILL.md"
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("Get(%s): %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: the traversal fixture must be fetchable so a 404 cannot stand in for validation", resp.StatusCode)
	}
}

func TestInstallFromGitHubRejectsInvalidRefBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name string
		ref  string
	}{
		{"empty", ""},
		{"blank", "   "},
		{"no-separator", "demo"},
		{"trailing-separator-only", "xilistudios/"},
		{"absolute-path", "/etc/passwd"},
		{"empty-segment", "xilistudios//demo"},
		{"parent-traversal", "xilistudios/demo/../../etc"},
		{"parent-traversal-that-would-install", "xilistudios/demo/skills/../skills/memory"},
		{"dot-segment", "xilistudios/demo/skills/."},
		{"backslash", `xilistudios/demo/skills/..\..\etc`},
		{"non-http-scheme", "ftp:/xilistudios/demo"},
		{"foreign-host", "https://evil.example/x/y"},
		{"host-prefix-lookalike", "https://github.com.evil.example/x/y"},
		{"scp-like-git-remote", "git@github.com:xilistudios/demo.git"},
		{"query-string", "xilistudios/demo/skills/memory?raw=1"},
		{"non-ascii-segment", "xilistudios/demo/skills/mémory"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, recorder := newRecordingSkillFetchServer(t)
			si := newTestInstaller(t, server)

			err := si.InstallFromGitHub(context.Background(), tc.ref)
			if err == nil {
				t.Fatalf("InstallFromGitHub(%q) = nil error, want a rejection", tc.ref)
			}
			if !strings.Contains(err.Error(), "invalid skill reference") {
				t.Fatalf("error = %v, want the ref-validation error, not an HTTP failure", err)
			}
			if paths := recorder.Paths(); len(paths) != 0 {
				t.Fatalf("server saw %d request(s) %v for %q, want none: the ref must be validated before any I/O", len(paths), paths, tc.ref)
			}
			entries, err := os.ReadDir(si.Workspace())
			if err != nil {
				t.Fatalf("read workspace: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("workspace has %d entries after a rejected install, want 0", len(entries))
			}
		})
	}
}

func TestInstallFromGitHubUnknownSubpathFails(t *testing.T) {
	server := newSkillFetchServer(t)
	si := newTestInstaller(t, server)

	err := si.InstallFromGitHub(context.Background(), "xilistudios/demo/skills/nope")
	if err == nil {
		t.Fatal("InstallFromGitHub() = nil error, want an HTTP 404 failure")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("error = %v, want it to mention HTTP 404", err)
	}
	if _, statErr := os.Stat(filepath.Join(si.Workspace(), "skills", "nope")); !os.IsNotExist(statErr) {
		t.Fatalf("stat skill dir err = %v, want IsNotExist", statErr)
	}
}

func TestInstallFromGitHubRefusesExistingSkill(t *testing.T) {
	server := newSkillFetchServer(t)
	si := newTestInstaller(t, server)

	existing := filepath.Join(si.Workspace(), "skills", "memory")
	if err := os.MkdirAll(existing, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	err := si.InstallFromGitHub(context.Background(), "xilistudios/demo/skills/memory")
	if err == nil {
		t.Fatal("InstallFromGitHub() = nil error, want the existing skill to be refused")
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("error = %v, want an already-exists failure", err)
	}
}

func TestParseSkillRef(t *testing.T) {
	cases := []struct {
		ref     string
		owner   string
		repo    string
		subpath string
		name    string
	}{
		{"xilistudios/demo", "xilistudios", "demo", "", "demo"},
		{"xilistudios/demo/skills/memory", "xilistudios", "demo", "skills/memory", "memory"},
		{"  xilistudios/demo/skills/memory/  ", "xilistudios", "demo", "skills/memory", "memory"},
		{"xilistudios/demo.git", "xilistudios", "demo", "", "demo"},
		{"github.com/xilistudios/demo/skills/memory", "xilistudios", "demo", "skills/memory", "memory"},
		{"https://github.com/xilistudios/demo/skills/memory", "xilistudios", "demo", "skills/memory", "memory"},
	}

	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			ref, err := parseSkillRef(tc.ref)
			if err != nil {
				t.Fatalf("parseSkillRef(%q) error = %v", tc.ref, err)
			}
			if ref.owner != tc.owner || ref.repo != tc.repo || ref.subpath != tc.subpath || ref.name != tc.name {
				t.Fatalf("parseSkillRef(%q) = %+v, want owner=%q repo=%q subpath=%q name=%q",
					tc.ref, ref, tc.owner, tc.repo, tc.subpath, tc.name)
			}
		})
	}
}
func TestSkillNameForMatchesTheInstalledDirectory(t *testing.T) {
	cases := []struct {
		ref  string
		name string
	}{
		{"xilistudios/demo", "demo"},
		{"xilistudios/demo.git", "demo"},
		{"xilistudios/demo/skills/memory", "memory"},
		{"xilistudios/demo/skills/memory.git", "memory"},
		{"https://github.com/xilistudios/demo/skills/memory/", "memory"},
		{"  xilistudios/demo.git  ", "demo"},
	}

	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			si := newTestInstaller(t, newSkillFetchServer(t))

			name, err := SkillNameFor(tc.ref)
			if err != nil {
				t.Fatalf("SkillNameFor(%q) error = %v", tc.ref, err)
			}
			if name != tc.name {
				t.Fatalf("SkillNameFor(%q) = %q, want %q", tc.ref, name, tc.name)
			}

			if err := si.InstallFromGitHub(context.Background(), tc.ref); err != nil {
				t.Fatalf("InstallFromGitHub(%q) error = %v", tc.ref, err)
			}
			if _, err := os.Stat(filepath.Join(si.Workspace(), "skills", name, "SKILL.md")); err != nil {
				t.Fatalf("SkillNameFor(%q) = %q but the installer wrote elsewhere: %v", tc.ref, name, err)
			}
		})
	}
}

func TestSkillNameForRejectsInvalidRef(t *testing.T) {
	if _, err := SkillNameFor("xilistudios/demo/../../etc"); err == nil {
		t.Fatal("SkillNameFor() = nil error, want a rejection")
	}
}
