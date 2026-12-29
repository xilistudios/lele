package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/xilistudios/lele/pkg/keyring"
	"github.com/xilistudios/lele/pkg/logger"
)

const (
	secretsSource          = "cli"
	secretsTimestampLayout = "2006-01-02 15:04"
	secretsScopeAllLabel   = "all agents"
)

var secretsUsage = map[string]string{
	"list":   "lele secrets list [query] [--json]",
	"show":   "lele secrets show <name> [--json]",
	"get":    "lele secrets get <name>",
	"set":    "lele secrets set <name> [--value <v> | --stdin] [--description <d>] [--tag <t>]… [--scope <agent-id>]…",
	"update": "lele secrets update <name> [--value <v> | --stdin] [--description <d>] [--tag <t>]… [--scope <agent-id>]…  (flags you omit are cleared)",
	"remove": "lele secrets remove <name>",
	"status": "lele secrets status",
}

var secretsValueFlags = map[string]bool{
	"--value":       true,
	"--description": true,
	"--tag":         true,
	"--scope":       true,
}

type secretsShowView struct {
	keyring.SecretMeta
	ValueMasked string `json:"value_masked"`
}

type secretsListArgs struct {
	query string
	json  bool
}

type secretsShowArgs struct {
	name string
	json bool
}

type secretsWriteArgs struct {
	name        string
	value       string
	hasValue    bool
	stdin       bool
	description string
	tags        []string
	scope       []string
}

var secretsCmd = func() {
	logger.SetQuiet(true)
	if code := runSecrets(os.Stdout, os.Args[2:]); code != 0 {
		os.Exit(code)
	}
}

func runSecrets(w io.Writer, args []string) int {
	if len(args) == 0 {
		writeSecretsHelp(w)
		return 0
	}
	switch args[0] {
	case "list":
		return runSecretsList(w, args[1:])
	case "show":
		return runSecretsShow(w, args[1:])
	case "get":
		return runSecretsGet(w, args[1:])
	case "set":
		return runSecretsSet(w, args[1:])
	case "update":
		return runSecretsUpdate(w, args[1:])
	case "remove", "rm", "delete":
		return runSecretsRemove(w, args[1:])
	case "status":
		return runSecretsStatus(w, args[1:])
	case "help", "--help", "-h":
		writeSecretsHelp(w)
		return 0
	default:
		fmt.Fprintf(w, "Unknown secrets command: %s\n", args[0])
		writeSecretsHelp(w)
		return 1
	}
}

func secretsHelp() {
	writeSecretsHelp(os.Stdout)
}

func writeSecretsHelp(w io.Writer) {
	fmt.Fprint(w, secretsHelpText)
}

func secretsUsageError(w io.Writer, sub string, err error) {
	fmt.Fprintf(w, "✗ %v\n", err)
	fmt.Fprintf(w, "Usage: %s\n", secretsUsage[sub])
	fmt.Fprintln(w, "Run 'lele secrets --help' for details.")
}

func openSecretsService() (*keyring.Service, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	svc := newKeyringService(cfg)
	if svc == nil {
		return nil, errors.New("keyring module is disabled (set keyring.enabled=true in config)")
	}
	return svc, nil
}

func secretsFail(w io.Writer, err error, name string) int {
	if errors.Is(err, keyring.ErrNotFound) {
		fmt.Fprintf(w, "✗ secret not found: %s\n", name)
		return 1
	}
	fmt.Fprintf(w, "✗ %v\n", err)
	return 1
}

func writeSecretsJSON(w io.Writer, payload interface{}) int {
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	fmt.Fprintln(w, string(data))
	return 0
}

func secretsPosArgs(args []string) ([]string, error) {
	return parseMCPFlags(args, mcpParseSpec{})
}

func secretsRequiredName(pos []string) (string, error) {
	switch len(pos) {
	case 0:
		return "", errors.New("missing secret name")
	case 1:
		name := strings.TrimSpace(pos[0])
		if name == "" {
			return "", errors.New("secret name must not be empty")
		}
		return name, nil
	default:
		return "", fmt.Errorf("expected one secret name, got %d", len(pos))
	}
}

func secretsHasFlag(args []string, flag string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		name, _, hasInline := splitMCPFlag(arg)
		if name == flag {
			return true
		}
		if !hasInline && secretsValueFlags[name] {
			i++
		}
	}
	return false
}

func secretsStamp(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format(secretsTimestampLayout)
}

func secretsOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func secretsScopeLabel(scope []string) string {
	if len(scope) == 0 {
		return secretsScopeAllLabel
	}
	return strings.Join(scope, ", ")
}

func secretsField(w io.Writer, label, value string) {
	fmt.Fprintf(w, "  %-12s %s\n", label, value)
}

func parseSecretsListArgs(args []string) (secretsListArgs, error) {
	var a secretsListArgs
	pos, err := parseMCPFlags(args, mcpParseSpec{bools: map[string]*bool{"--json": &a.json}})
	if err != nil {
		return a, err
	}
	if len(pos) > 1 {
		return a, fmt.Errorf("expected at most one search query, got %d", len(pos))
	}
	if len(pos) == 1 {
		a.query = pos[0]
	}
	return a, nil
}

func runSecretsList(w io.Writer, args []string) int {
	a, err := parseSecretsListArgs(args)
	if err != nil {
		secretsUsageError(w, "list", err)
		return 1
	}
	svc, err := openSecretsService()
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	metas, err := secretsMetas(svc, a.query)
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	if a.json {
		if metas == nil {
			metas = []keyring.SecretMeta{}
		}
		return writeSecretsJSON(w, metas)
	}
	if len(metas) == 0 {
		if a.query != "" {
			fmt.Fprintf(w, "No secrets match %s.\n", a.query)
		} else {
			fmt.Fprintln(w, "No secrets stored.")
		}
		return 0
	}
	writeSecretsTable(w, metas)
	return 0
}

func secretsMetas(svc *keyring.Service, query string) ([]keyring.SecretMeta, error) {
	if query == "" {
		return svc.ListAll()
	}
	return svc.Search(query)
}

func writeSecretsTable(w io.Writer, metas []keyring.SecretMeta) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tDESCRIPTION\tTAGS\tSCOPE\tUPDATED")
	for _, m := range metas {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
			m.Name,
			mcpTruncate(m.Description, mcpDescriptionMax),
			strings.Join(m.Tags, ", "),
			secretsScopeLabel(m.Scope),
			secretsStamp(m.UpdatedAt),
		)
	}
	tw.Flush()
}

func parseSecretsShowArgs(args []string) (secretsShowArgs, error) {
	var a secretsShowArgs
	pos, err := parseMCPFlags(args, mcpParseSpec{bools: map[string]*bool{"--json": &a.json}})
	if err != nil {
		return a, err
	}
	name, err := secretsRequiredName(pos)
	if err != nil {
		return a, err
	}
	a.name = name
	return a, nil
}

func runSecretsShow(w io.Writer, args []string) int {
	a, err := parseSecretsShowArgs(args)
	if err != nil {
		secretsUsageError(w, "show", err)
		return 1
	}
	svc, err := openSecretsService()
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	meta, err := secretsFindMeta(svc, a.name)
	if err != nil {
		return secretsFail(w, err, a.name)
	}
	raw, err := svc.GetRaw(a.name)
	if err != nil {
		return secretsFail(w, err, a.name)
	}
	masked := maskAPIKey(raw)
	if a.json {
		return writeSecretsJSON(w, secretsShowView{SecretMeta: meta, ValueMasked: masked})
	}
	fmt.Fprintf(w, "Secret %s\n", meta.Name)
	secretsField(w, "description:", secretsOrDash(meta.Description))
	secretsField(w, "value:", masked)
	secretsField(w, "tags:", secretsOrDash(strings.Join(meta.Tags, ", ")))
	secretsField(w, "scope:", secretsScopeLabel(meta.Scope))
	secretsField(w, "created:", secretsStamp(meta.CreatedAt))
	secretsField(w, "updated:", secretsStamp(meta.UpdatedAt))
	secretsField(w, "created by:", secretsOrDash(meta.CreatedBy))
	return 0
}

func secretsFindMeta(svc *keyring.Service, name string) (keyring.SecretMeta, error) {
	metas, err := svc.ListAll()
	if err != nil {
		return keyring.SecretMeta{}, err
	}
	for _, m := range metas {
		if m.Name == name {
			return m, nil
		}
	}
	return keyring.SecretMeta{}, keyring.ErrNotFound
}

func runSecretsGet(w io.Writer, args []string) int {
	pos, err := secretsPosArgs(args)
	if err != nil {
		secretsUsageError(os.Stderr, "get", err)
		return 1
	}
	name, err := secretsRequiredName(pos)
	if err != nil {
		secretsUsageError(os.Stderr, "get", err)
		return 1
	}
	svc, err := openSecretsService()
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ %v\n", err)
		return 1
	}
	value, err := svc.GetRaw(name)
	if err != nil {
		return secretsFail(os.Stderr, err, name)
	}
	fmt.Fprintln(w, value)
	return 0
}

func parseSecretsWriteArgs(args []string) (secretsWriteArgs, error) {
	var a secretsWriteArgs
	pos, err := parseMCPFlags(args, mcpParseSpec{
		values: map[string]*string{
			"--value":       &a.value,
			"--description": &a.description,
		},
		repeats: map[string]*[]string{
			"--tag":   &a.tags,
			"--scope": &a.scope,
		},
		bools: map[string]*bool{"--stdin": &a.stdin},
	})
	if err != nil {
		return a, err
	}
	name, err := secretsRequiredName(pos)
	if err != nil {
		return a, err
	}
	a.name = name
	a.hasValue = secretsHasFlag(args, "--value")
	if a.hasValue && a.stdin {
		return a, errors.New("--value and --stdin are mutually exclusive")
	}
	return a, nil
}

func secretsTrimOneNewline(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2]
	}
	if strings.HasSuffix(s, "\n") {
		return s[:len(s)-1]
	}
	return s
}

func secretsResolveValue(a secretsWriteArgs, prompt bool) (string, bool, error) {
	switch {
	case a.stdin:
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", false, fmt.Errorf("reading value from stdin: %w", err)
		}
		return secretsTrimOneNewline(string(data)), true, nil
	case a.hasValue:
		return a.value, true, nil
	case !prompt:
		return "", false, nil
	case !term.IsTerminal(int(os.Stdin.Fd())):
		return "", false, errors.New("no value: pass --value, --stdin, or run in a terminal")
	default:
		v, err := secretsReadHiddenValue()
		if err != nil {
			return "", false, err
		}
		return v, true, nil
	}
}

func secretsReadHiddenValue() (string, error) {
	fmt.Fprint(os.Stderr, "Value: ")
	data, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("reading value: %w", err)
	}
	return string(data), nil
}

func runSecretsSet(w io.Writer, args []string) int {
	a, err := parseSecretsWriteArgs(args)
	if err != nil {
		secretsUsageError(w, "set", err)
		return 1
	}
	svc, err := openSecretsService()
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	value, _, err := secretsResolveValue(a, true)
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	if value == "" {
		fmt.Fprintln(w, "✗ value must not be empty")
		return 1
	}
	if err := svc.SetFromUI(a.name, value, a.description, a.tags, a.scope, secretsSource); err != nil {
		return secretsFail(w, err, a.name)
	}
	fmt.Fprintf(w, "✓ stored secret %s\n", a.name)
	return 0
}

func runSecretsUpdate(w io.Writer, args []string) int {
	a, err := parseSecretsWriteArgs(args)
	if err != nil {
		secretsUsageError(w, "update", err)
		return 1
	}
	svc, err := openSecretsService()
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	value, given, err := secretsResolveValue(a, false)
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	if given && value == "" {
		fmt.Fprintln(w, "✗ value must not be empty")
		return 1
	}
	if err := svc.UpdateFromUI(a.name, value, a.description, a.tags, a.scope, secretsSource); err != nil {
		return secretsFail(w, err, a.name)
	}
	fmt.Fprintf(w, "✓ updated secret %s\n", a.name)
	return 0
}

func runSecretsRemove(w io.Writer, args []string) int {
	pos, err := secretsPosArgs(args)
	if err != nil {
		secretsUsageError(w, "remove", err)
		return 1
	}
	name, err := secretsRequiredName(pos)
	if err != nil {
		secretsUsageError(w, "remove", err)
		return 1
	}
	svc, err := openSecretsService()
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	if err := svc.DeleteFromUI(name, secretsSource); err != nil {
		return secretsFail(w, err, name)
	}
	fmt.Fprintf(w, "✓ deleted secret %s\n", name)
	return 0
}

func runSecretsStatus(w io.Writer, args []string) int {
	if _, err := secretsPosArgs(args); err != nil {
		secretsUsageError(w, "status", err)
		return 1
	}
	svc, err := openSecretsService()
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	return secretsStatus(w, svc)
}

func secretsStatus(w io.Writer, svc *keyring.Service) int {
	if err := svc.EnsureOpen(); err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	metas, err := svc.ListAll()
	if err != nil {
		fmt.Fprintf(w, "✗ %v\n", err)
		return 1
	}
	fmt.Fprintf(w, "enabled: %v\n", svc.Enabled())
	fmt.Fprintf(w, "backend: %v\n", svc.Backend())
	fmt.Fprintf(w, "secrets: %d\n", len(metas))
	return 0
}

const secretsHelpText = `lele secrets — keyring secrets

Usage:
  lele secrets list [query] [--json]
  lele secrets show <name> [--json]
  lele secrets get <name>
  lele secrets set <name> [--value <v> | --stdin] [flags]
  lele secrets update <name> [--value <v> | --stdin] [flags]
  lele secrets remove <name>
  lele secrets status

Subcommands:
  list                    List stored secrets (never prints values)
  show <name>             Metadata plus the masked value
  get <name>              Print the raw value (pipe friendly)
  set <name>              Create or replace a secret
  update <name>           Replace an existing secret's fields; no value flag keeps the value
  remove <name>           Delete a secret (aliases: rm, delete)
  status                  Keyring state: enabled, backend, secret count

Common flags:
  --json                  list/show: emit JSON instead of the human output
  --                      end of flags (for a secret name starting with '-')

set/update flags:
  --value <v>             value to store, verbatim (mutually exclusive with --stdin)
  --stdin                 read the value from stdin, one trailing newline stripped
  --description <d>       what the LLM sees before the secret is loaded
  --tag <t>               tag (repeatable)
  --scope <agent-id>      agent allowed to read the secret (repeatable; empty = all agents)

On a terminal, set without --value or --stdin prompts for the value with echo
disabled. update never prompts: with neither flag the stored value is kept.
update replaces the fields you pass and clears the ones you omit, so an update
without --scope makes the secret readable by every agent.

Examples:
  lele secrets list
  lele secrets list openai
  lele secrets show openai.api_key
  lele secrets get openai.api_key | pbcopy
  lele secrets set openai.api_key --description "OpenAI API key" --tag llm
  lele secrets set github.token --stdin --scope coder < token.txt
  lele secrets update openai.api_key --description "rotated 2026-11"
  lele secrets remove old.token
  lele secrets status

Security:
  list and show never print values; only get does, and only because you asked.
  Prefer the hidden prompt or --stdin over --value: a --value argument ends up in
  your shell history and is visible in the process list.
  scope restricts which agents can read a secret through the secret tool; an
  empty scope means every agent can read it.
  status opens the vault, so it initializes the master key on first use.
  The vault lives at <lele dir>/keyring.enc; the master key sits in the OS
  keychain or, with the file backend, at <lele dir>/keyring.key.
`
