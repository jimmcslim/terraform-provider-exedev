package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/benjamin-lykins/terraform-provider-exedev/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// fakeExeDev is an in-memory exe.dev that answers the commands the provider
// sends, so plan and apply can run through Terraform without an account.
// Its JSON shapes are copied from the live account (see the fixtures below).
type fakeExeDev struct {
	mu           sync.Mutex
	vms          map[string]map[string]any // vm_name -> ls --json entry
	integrations []map[string]any          // integrations list --json entries
	commands     []string                  // every command received, in order
}

func newFakeExeDev(t *testing.T, lsJSON, integrationsJSON string) (*fakeExeDev, *client.Client) {
	t.Helper()
	f := &fakeExeDev{vms: map[string]map[string]any{}}
	var ls struct {
		VMs []map[string]any `json:"vms"`
	}
	if err := json.Unmarshal([]byte(lsJSON), &ls); err != nil {
		t.Fatal(err)
	}
	for _, vm := range ls.VMs {
		f.vms[vm["vm_name"].(string)] = vm
	}
	if err := json.Unmarshal([]byte(integrationsJSON), &f.integrations); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, client.NewWithBaseURL("test-token", srv.URL)
}

// testProviderFactories returns provider factories wired to c.
func testProviderFactories(c *client.Client) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"exedev": providerserver.NewProtocol6WithError(&ExeDevProvider{client: c}),
	}
}

// requireTerraform skips the test unless a Terraform CLI is available.
func requireTerraform(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC_TERRAFORM_PATH") != "" {
		return
	}
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("needs a Terraform CLI: set TF_ACC_TERRAFORM_PATH")
	}
}

// writes returns the commands received that change something.
func (f *fakeExeDev) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.commands {
		if c != "ls --json" && c != "integrations list --json" {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeExeDev) resetCommands() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = nil
}

// mutate runs fn on the fake's state, as a change made outside Terraform.
func (f *fakeExeDev) mutate(fn func(f *fakeExeDev)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeExeDev) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	cmd := string(body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, cmd)
	out, err := f.exec(splitCommand(cmd))
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeExeDev) exec(args []string) (any, error) {
	pos, flags := splitFlags(args)
	join := strings.Join(pos, " ")
	switch {
	case join == "ls":
		vms := []map[string]any{}
		for _, vm := range f.vms {
			vms = append(vms, vm)
		}
		return map[string]any{"vms": vms}, nil
	case join == "integrations list":
		return f.integrations, nil
	case pos[0] == "new":
		return f.newVM(flags)
	case pos[0] == "rename" && len(pos) == 3:
		vm, ok := f.vms[pos[1]]
		if !ok {
			return nil, fmt.Errorf("no VM %s", pos[1])
		}
		delete(f.vms, pos[1])
		vm["vm_name"] = pos[2]
		vm["https_url"] = "https://" + pos[2] + ".exe.xyz"
		f.vms[pos[2]] = vm
		for _, in := range f.integrations {
			in["attachments"] = replaceString(attachments(in), "vm:"+pos[1], "vm:"+pos[2])
		}
		return map[string]any{}, nil
	case pos[0] == "resize" && len(pos) == 2:
		vm, ok := f.vms[pos[1]]
		if !ok {
			return nil, fmt.Errorf("no VM %s", pos[1])
		}
		if v, ok := flags["cpu"]; ok {
			var n int
			fmt.Sscan(v[0], &n)
			vm["allocated_cpus"] = n
		}
		if v, ok := flags["memory"]; ok {
			b, _ := parseSize(v[0])
			vm["memory_capacity_bytes"] = b
		}
		if v, ok := flags["disk"]; ok {
			b, _ := parseSize(v[0])
			if cur := toInt64(vm["disk_capacity_bytes"]); b <= cur {
				return nil, fmt.Errorf("disk must be larger than current size")
			}
			vm["disk_capacity_bytes"] = b
		}
		return map[string]any{}, nil
	case pos[0] == "tag" && len(pos) >= 3:
		vm, ok := f.vms[pos[1]]
		if !ok {
			return nil, fmt.Errorf("no VM %s", pos[1])
		}
		tags := stringsOf(vm["tags"])
		for _, t := range pos[2:] {
			if _, del := flags["d"]; del {
				tags = slices.DeleteFunc(tags, func(s string) bool { return s == t })
			} else if !slices.Contains(tags, t) {
				tags = append(tags, t)
			}
		}
		if len(tags) == 0 {
			delete(vm, "tags")
		} else {
			vm["tags"] = tags
		}
		return map[string]any{}, nil
	case pos[0] == "rm" && len(pos) == 2:
		delete(f.vms, pos[1])
		return map[string]any{}, nil
	case len(pos) >= 2 && pos[0] == "integrations":
		return f.integrationsCmd(pos[1:], flags)
	}
	return nil, fmt.Errorf("fake exe.dev: unknown command %q", join)
}

func (f *fakeExeDev) newVM(flags map[string][]string) (any, error) {
	name := first(flags["name"])
	vm := map[string]any{
		"vm_name": name, "image": first(flags["image"]), "status": "running", "region": "syd",
		"allocated_cpus": 2, "memory_capacity_bytes": 8 * gib, "disk_capacity_bytes": 20 * gib,
		"https_url": "https://" + name + ".exe.xyz", "ssh_dest": name + ".exe.xyz",
	}
	if v := first(flags["cpu"]); v != "" {
		var n int
		fmt.Sscan(v, &n)
		vm["allocated_cpus"] = n
	}
	if v := first(flags["memory"]); v != "" {
		vm["memory_capacity_bytes"], _ = parseSize(v)
	}
	if v := first(flags["disk"]); v != "" {
		vm["disk_capacity_bytes"], _ = parseSize(v)
	}
	if t := flags["tag"]; len(t) > 0 {
		vm["tags"] = t
	}
	f.vms[name] = vm
	for _, i := range flags["integration"] {
		in := f.findIntegration(i, false)
		if in == nil {
			return nil, fmt.Errorf("no integration %s", i)
		}
		in["attachments"] = append(attachments(in), "vm:"+name)
	}
	return map[string]any{"vm_name": name}, nil
}

func (f *fakeExeDev) integrationsCmd(pos []string, flags map[string][]string) (any, error) {
	_, team := flags["team"]
	switch pos[0] {
	case "add":
		if pos[1] != "github" {
			return nil, fmt.Errorf("fake exe.dev only adds github integrations")
		}
		repo := first(flags["repository"])
		in := map[string]any{
			"name": first(flags["name"]), "type": "github", "repositories": []string{repo},
			"attachments": append([]string{}, flags["attach"]...), "isTeam": team, "comment": first(flags["comment"]),
			"config": map[string]any{"repositories": []string{repo}, "installation_id": 123},
		}
		f.integrations = append(f.integrations, in)
		setGitHubBool(in, "readOnly", "readonly", flags["readonly"])
		setGitHubBool(in, "actAsUser", "act_as_user", flags["act-as-user"])
		return map[string]any{}, nil
	case "edit":
		in := f.findIntegration(pos[1], team)
		if in == nil {
			return nil, fmt.Errorf("no integration %s", pos[1])
		}
		if v, ok := flags["repository"]; ok {
			in["repositories"] = v
			in["config"].(map[string]any)["repositories"] = v
		}
		if v, ok := flags["comment"]; ok {
			in["comment"] = v[0]
		}
		setGitHubBool(in, "readOnly", "readonly", flags["readonly"])
		setGitHubBool(in, "actAsUser", "act_as_user", flags["act-as-user"])
		return map[string]any{}, nil
	case "rename":
		in := f.findIntegration(pos[1], team)
		if in == nil {
			return nil, fmt.Errorf("no integration %s", pos[1])
		}
		in["name"] = pos[2]
		return map[string]any{}, nil
	case "attach", "detach":
		in := f.findIntegration(pos[1], team)
		if in == nil {
			return nil, fmt.Errorf("no integration %s", pos[1])
		}
		att := attachments(in)
		if pos[0] == "attach" {
			if slices.Contains(att, pos[2]) {
				return nil, fmt.Errorf("already attached")
			}
			att = append(att, pos[2])
		} else {
			if !slices.Contains(att, pos[2]) {
				return nil, fmt.Errorf("not attached")
			}
			att = slices.DeleteFunc(att, func(s string) bool { return s == pos[2] })
		}
		in["attachments"] = att
		return map[string]any{}, nil
	case "remove":
		n := len(f.integrations)
		f.integrations = slices.DeleteFunc(f.integrations, func(in map[string]any) bool {
			return in["name"] == pos[1] && in["isTeam"] == team
		})
		if len(f.integrations) == n {
			return nil, fmt.Errorf("no integration %s", pos[1])
		}
		return map[string]any{}, nil
	}
	return nil, fmt.Errorf("fake exe.dev: unknown integrations command %q", pos[0])
}

// setGitHubBool sets a github flag the way the live API reports it: the
// keys are present, as true, only when the flag is on.
func setGitHubBool(in map[string]any, topKey, configKey string, v []string) {
	if v == nil {
		return
	}
	cfg := in["config"].(map[string]any)
	if v[0] == "" || v[0] == "true" {
		in[topKey], cfg[configKey] = true, true
	} else {
		delete(in, topKey)
		delete(cfg, configKey)
	}
}

func (f *fakeExeDev) findIntegration(name string, team bool) map[string]any {
	for _, in := range f.integrations {
		if in["name"] == name && in["isTeam"] == team {
			return in
		}
	}
	return nil
}

func attachments(in map[string]any) []string { return stringsOf(in["attachments"]) }

func stringsOf(v any) []string {
	switch s := v.(type) {
	case []string:
		return append([]string{}, s...)
	case []any:
		out := make([]string, 0, len(s))
		for _, e := range s {
			out = append(out, e.(string))
		}
		return out
	}
	return []string{}
}

func replaceString(ss []string, from, to string) []string {
	for i, s := range ss {
		if s == from {
			ss[i] = to
		}
	}
	return ss
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// splitCommand splits a command line the way client.ShellQuote quotes it:
// spaces separate words, '…' is literal and \ escapes one character.
func splitCommand(s string) []string {
	var words []string
	var cur strings.Builder
	inWord, inQuote, escaped := false, false, false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case inQuote:
			if r == '\'' {
				inQuote = false
			} else {
				cur.WriteRune(r)
			}
		case r == '\'':
			inQuote, inWord = true, true
		case r == '\\':
			escaped, inWord = true, true
		case r == ' ':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words
}

// splitFlags separates positional words from --flag[=value] words. --env
// takes its value from the next word, as buildNewCommand sends it.
func splitFlags(args []string) ([]string, map[string][]string) {
	var pos []string
	flags := map[string][]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
			continue
		}
		k, v, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !hasValue && k == "env" && i+1 < len(args) {
			i++
			v = args[i]
		}
		flags[k] = append(flags[k], v)
	}
	return pos, flags
}

// Fixtures recorded from the live account on 2026-12-29. dev01LsFixture is
// mcslim-dev01 as `ls --json` reports it; it has no env, command,
// setup_script or integrations keys.
const dev01LsFixture = `{"vms":[{"vm_name":"mcslim-dev01","image":"boldsoftware/exeuntu","tags":["devbox"],
 "allocated_cpus":2,"memory_capacity_bytes":8589934592,"disk_capacity_bytes":26843545600,
 "region":"syd","status":"running","dns_name":"mcslim-dev01.exe.xyz","ssh_dest":"mcslim-dev01.exe.xyz",
 "ssh_host":"mcslim-dev01.exe.xyz","https_url":"https://mcslim-dev01.exe.xyz"}]}`

// dev01IntegrationsFixture holds the wif integration attached to
// vm:mcslim-dev01 and a GitHub integration attached to a tag.
const dev01IntegrationsFixture = `[
 {"name":"tailscale-wif","type":"wif","target":"","repositories":null,"attachments":["vm:mcslim-dev01"],"isTeam":false,"comment":"",
  "audience":"api.tailscale.com/TnwKLQQaGU61CNTRL-kYicuTHKg611CNTRL","ttl":"5m","subject":"sub-T7OTKZTFAPAVDEMKJ25SYFYEX5",
  "issuer":"https://exe.dev/issuer/banquette-satyr-blunder","consumerType":"tailscale",
  "metadata":{"client_id":"TnwKLQQaGU61CNTRL-kYicuTHKg611CNTRL","tags":"tag:vm-exe-dev"},
  "config":{"audience":"api.tailscale.com/TnwKLQQaGU61CNTRL-kYicuTHKg611CNTRL","ttl":"5m","subject":"sub-T7OTKZTFAPAVDEMKJ25SYFYEX5",
   "issuer_id":"banquette-satyr-blunder","consumer_type":"tailscale",
   "metadata":{"client_id":"TnwKLQQaGU61CNTRL-kYicuTHKg611CNTRL","tags":"tag:vm-exe-dev"}}},
 {"name":"agilewallaby-ha","type":"github","repositories":["AgileWallaby/ha"],"attachments":["tag:agilewallaby-ha"],
  "isTeam":false,"comment":"","config":{"repositories":["AgileWallaby/ha"],"installation_id":123}}
]`
