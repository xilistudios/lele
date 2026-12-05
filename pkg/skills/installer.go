package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultCatalogURL = "https://raw.githubusercontent.com/xilistudios/awesome-lele/main/skills/index.json"

	defaultRawContentBaseURL = "https://raw.githubusercontent.com"

	rawContentBranch = "main"

	skillFileName = "SKILL.md"

	installerHTTPTimeout = 15 * time.Second
)

type SkillInstaller struct {
	workspace  string
	catalogURL string
	rawBaseURL string
	client     *http.Client
}

type AvailableSkill struct {
	Name        string   `json:"name"`
	Repository  string   `json:"repository"`
	Description string   `json:"description"`
	Author      string   `json:"author"`
	Tags        []string `json:"tags"`
}

type skillRef struct {
	owner   string
	repo    string
	subpath string
	name    string
}

var skillRefSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

var githubURLPrefixes = []string{
	"https://github.com/",
	"http://github.com/",
	"https://www.github.com/",
	"http://www.github.com/",
	"github.com/",
	"www.github.com/",
}

func NewSkillInstaller(workspace string) *SkillInstaller {
	return &SkillInstaller{
		workspace: workspace,
		client:    &http.Client{Timeout: installerHTTPTimeout},
	}
}

func (si *SkillInstaller) Workspace() string {
	return si.workspace
}

func (si *SkillInstaller) WithCatalogURL(catalogURL string) *SkillInstaller {
	si.catalogURL = strings.TrimSpace(catalogURL)
	return si
}

func (si *SkillInstaller) CatalogURL() string {
	if si.catalogURL != "" {
		return si.catalogURL
	}
	return DefaultCatalogURL
}

func SkillNameFor(repo string) (string, error) {
	ref, err := parseSkillRef(repo)
	if err != nil {
		return "", err
	}
	return ref.name, nil
}

func (si *SkillInstaller) InstallFromGitHub(ctx context.Context, repo string) error {
	ref, err := parseSkillRef(repo)
	if err != nil {
		return err
	}

	skillDir := filepath.Join(si.workspace, "skills", ref.name)
	if _, err := os.Stat(skillDir); err == nil {
		return fmt.Errorf("skill '%s' already exists", ref.name)
	}

	body, err := si.get(ctx, si.rawContentURL(ref.skillFilePath()))
	if err != nil {
		return fmt.Errorf("failed to fetch skill: %w", err)
	}

	if err := os.MkdirAll(skillDir, 0755); err != nil {
		return fmt.Errorf("failed to create skill directory: %w", err)
	}

	if err := os.WriteFile(filepath.Join(skillDir, skillFileName), body, 0644); err != nil {
		return fmt.Errorf("failed to write skill file: %w", err)
	}

	return nil
}

func (si *SkillInstaller) Uninstall(skillName string) error {
	if strings.Contains(skillName, "/") || strings.Contains(skillName, "\\") || strings.Contains(skillName, "..") || skillName == "" {
		return fmt.Errorf("invalid skill name: %q", skillName)
	}

	skillDir := filepath.Join(si.workspace, "skills", skillName)

	absDir, _ := filepath.Abs(skillDir)
	absSkills, _ := filepath.Abs(filepath.Join(si.workspace, "skills"))
	if !strings.HasPrefix(absDir, absSkills+string(filepath.Separator)) {
		return fmt.Errorf("invalid skill name")
	}

	if _, err := os.Stat(skillDir); os.IsNotExist(err) {
		return fmt.Errorf("skill '%s' not found", skillName)
	}

	if err := os.RemoveAll(skillDir); err != nil {
		return fmt.Errorf("failed to remove skill: %w", err)
	}

	return nil
}

func (si *SkillInstaller) ListAvailableSkills(ctx context.Context) ([]AvailableSkill, error) {
	body, err := si.get(ctx, si.CatalogURL())
	if err != nil {
		return nil, fmt.Errorf("failed to fetch skills list: %w", err)
	}

	var available []AvailableSkill
	if err := json.Unmarshal(body, &available); err != nil {
		return nil, fmt.Errorf("failed to parse skills list: %w", err)
	}

	for i := range available {
		if available[i].Tags == nil {
			available[i].Tags = []string{}
		}
	}

	return available, nil
}

func (si *SkillInstaller) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := si.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := readLimitedBody(resp)
	if err != nil {
		return nil, err
	}

	return body, nil
}

func (si *SkillInstaller) httpClient() *http.Client {
	if si.client != nil {
		return si.client
	}
	return &http.Client{Timeout: installerHTTPTimeout}
}

func (si *SkillInstaller) rawContentURL(path string) string {
	base := si.rawBaseURL
	if base == "" {
		base = defaultRawContentBaseURL
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}

func (r skillRef) skillFilePath() string {
	prefix := r.owner + "/" + r.repo + "/" + rawContentBranch
	if r.subpath == "" {
		return prefix + "/" + skillFileName
	}
	return prefix + "/" + r.subpath + "/" + skillFileName
}

func parseSkillRef(repo string) (skillRef, error) {
	trimmed := strings.TrimSpace(repo)
	lower := strings.ToLower(trimmed)
	for _, prefix := range githubURLPrefixes {
		if strings.HasPrefix(lower, prefix) {
			trimmed = trimmed[len(prefix):]
			break
		}
	}

	trimmed = strings.TrimSuffix(trimmed, "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")

	segments := strings.Split(trimmed, "/")
	if len(segments) < 2 {
		return skillRef{}, fmt.Errorf("invalid skill reference %q: expected owner/repo[/path]", repo)
	}

	for _, segment := range segments {
		if !skillRefSegmentPattern.MatchString(segment) {
			return skillRef{}, fmt.Errorf("invalid skill reference %q: %q is not a valid owner, repository or path segment", repo, segment)
		}
	}

	ref := skillRef{
		owner: segments[0],
		repo:  segments[1],
		name:  segments[len(segments)-1],
	}
	if len(segments) > 2 {
		ref.subpath = strings.Join(segments[2:], "/")
	}

	return ref, nil
}
