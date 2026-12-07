package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
)

func TestProjectCreationSameAgentTemplateCopiesSettingsWithoutIdentity(t *testing.T) {
	file := transferConfig(t, `# preserve this comment and unrelated content
[[providers]]
name = "shared"
api_key = "fixture-template-key"
base_url = "https://provider.invalid"
model = "model-template"
[[projects]]
name = "codex-template"
admin_from = "original-user"
reply_footer = false
disabled_commands = ["shell"]
[projects.agent]
type = "codex"
provider_refs = ["shared"]
[projects.agent.options]
provider = "shared"
model = "chosen-model"
mode = "workspace-write"
max_tokens = 4096
codex_home = "/old/home"
[projects.agent.options.env]
HOME = "/old/home"
CUSTOM_SETTING = "preserve"
[[projects.platforms]]
type = "feishu"
[projects.platforms.options]
app_id = "old-app"
app_secret = "old-app-secret"
allow_from = "original-user"
[projects.heartbeat]
enabled = true
session_key = "old-private-chat"
[[projects]]
name = "claude-template"
[projects.agent]
type = "claudecode"
`)
	dataDir := t.TempDir()
	options, err := ProjectCreationOptions(dataDir, "codex")
	if err != nil || !slices.Equal(options.Templates, []string{"codex-template"}) {
		t.Fatal("template selector includes another agent type", err)
	}
	wrong := projectcreate.Plan{Items: []projectcreate.Spec{{Name: "new-project", BotName: "New robot", Agent: "codex", Template: "claude-template"}}}
	if _, err := PreviewProjectCreation(dataDir, wrong); err == nil {
		t.Fatal("backend accepted a forged cross-agent template")
	}
	wrong.Items[0].Template = "codex-template"
	plan, err := PreviewProjectCreation(dataDir, wrong)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(file)
	credentials := projectcreate.Credentials{AppID: "new-app", AppSecret: "new-app-secret", Owner: "new-app-owner", Platform: "feishu"}
	if err := ApplyProjectCreation(dataDir, "batch:0", plan.Items[0], credentials); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(file)
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatal("creation rewrote existing config")
	}
	configMu.Lock()
	cfg, err := loadLocked()
	configMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	newProject := findProjectConfig(cfg, "new-project")
	if newProject.AdminFrom != credentials.Owner || newProject.Agent.Options["provider"] != "shared" || newProject.Agent.Options["model"] != "chosen-model" || newProject.Agent.Options["mode"] != "workspace-write" || newProject.ReplyFooter == nil || *newProject.ReplyFooter || !slices.Contains(newProject.DisabledCommands, "shell") {
		t.Fatal("template settings were omitted")
	}
	if newProject.Agent.Providers[0].APIKey != "fixture-template-key" || newProject.Agent.Providers[0].Model != "model-template" || newProject.Platforms[0].Options["app_id"] != credentials.AppID || newProject.Heartbeat.Enabled == nil || *newProject.Heartbeat.Enabled || newProject.Heartbeat.SessionKey != "" {
		t.Fatal("providers or independent identity/automation settings are wrong")
	}
	if newProject.Agent.Options["codex_home"] != filepath.Join(dataDir, "managed-projects", "new-project", "home", ".codex") {
		t.Fatal("template agent home was shared")
	}
	if newProject.Agent.Options["max_tokens"] != int64(4096) {
		t.Fatal("template option integer changed type")
	}
	if err := ApplyProjectCreation(dataDir, "batch:0", plan.Items[0], credentials); err != nil {
		t.Fatal("durable creation replay was not idempotent", err)
	}
	repeated, _ := os.ReadFile(file)
	if string(repeated) != string(after) {
		t.Fatal("replay rewrote config")
	}
	if err := ApplyProjectCreation(dataDir, "another-batch:0", plan.Items[0], credentials); err == nil {
		t.Fatal("another batch claimed an existing project")
	}
}

func TestProjectCreationRejectsRuntimeChildSymlinkBeforeWriting(t *testing.T) {
	file := transferConfig(t, "[[projects]]\nname='source'\n[projects.agent]\ntype='codex'\n")
	dir, outside := t.TempDir(), t.TempDir()
	root := filepath.Join(dir, "managed-projects", "new")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "home")); err != nil {
		t.Skip("symlinks unavailable", err)
	}
	before, _ := os.ReadFile(file)
	plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{{Name: "new", BotName: "New", Agent: "codex", Template: "source"}}})
	if err != nil {
		t.Fatal(err)
	}
	err = ApplyProjectCreation(dir, "batch:0", plan.Items[0], projectcreate.Credentials{AppID: "new-app", AppSecret: "secret", Owner: "admin", Platform: "feishu"})
	if err == nil {
		t.Fatal("runtime child link escaped")
	}
	after, _ := os.ReadFile(file)
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 || string(after) != string(before) {
		t.Fatal("rejected creation had side effects")
	}
}

func TestProjectCreationServiceTemplatesRequireIndependentEndpoints(t *testing.T) {
	transferConfig(t, "[[projects]]\nname='source'\n[projects.agent]\ntype='reasonix'\n[projects.agent.options]\nserve_url='http://127.0.0.1:8080'\n")
	dir := t.TempDir()
	item := projectcreate.Spec{Name: "new", BotName: "New", Agent: "reasonix", Template: "source", Endpoint: "http://127.0.0.1:8080/"}
	if _, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{item}}); err == nil {
		t.Fatal("shared live endpoint accepted")
	}
	item.Endpoint = "http://127.0.0.1:8081"
	plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{item}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyProjectCreation(dir, "batch:0", plan.Items[0], projectcreate.Credentials{AppID: "new-app", AppSecret: "secret", Owner: "admin", Platform: "feishu"}); err != nil {
		t.Fatal(err)
	}
	configMu.Lock()
	cfg, err := loadLocked()
	configMu.Unlock()
	if err != nil || findProjectConfig(cfg, "new").Agent.Options["serve_url"] != item.Endpoint {
		t.Fatal("independent endpoint lost", err)
	}
}

func TestProjectCreationRejectsChangedTemplateAndDuplicateNames(t *testing.T) {
	transferConfig(t, `
[[projects]]
name = "source"
[projects.agent]
type = "codex"
[[projects.agent.providers]]
name = "api"
base_url = "https://old.invalid"
api_key = "old-key"
`)
	dir := t.TempDir()
	plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{{Name: "new", BotName: "Robot", Agent: "codex", Template: "source"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EditProjectProvider("source", ProviderEditRequest{Name: "api", BaseURL: "https://new.invalid", APIKey: "new-key"}); err != nil {
		t.Fatal(err)
	}
	if err := ApplyProjectCreation(dir, "batch:0", plan.Items[0], projectcreate.Credentials{AppID: "app", AppSecret: "secret", Owner: "owner", Platform: "feishu"}); err == nil {
		t.Fatal("changed template was silently copied")
	}
	for _, name := range []string{"../escape", "..", "SOURCE"} {
		plan.Items[0].Name, plan.Items[0].Revision = name, ""
		if _, err := PreviewProjectCreation(dir, plan); err == nil {
			t.Fatal("unsafe or duplicate name accepted", name)
		}
	}
}
