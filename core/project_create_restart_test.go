package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestProjectCreationOneRestartPromptAndPersistentChoice(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "confirm"}[confirm], func(t *testing.T) {
			f := newLiveFixture(t)
			a, _ := workflowOwners(f)
			f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: a.Project, Platform: a.Platform, User: a.User}})
			if err := f.rm.SetProjectCreation(ProjectCreationCallbacks{}, nil, ""); err != nil {
				t.Fatal(err)
			}
			p := f.rm.creation
			p.cancel()
			<-p.stopped
			p.ctx = context.Background()
			durable := &durableNoticePlatform{liveTestPlatform: f.pa}
			f.a.platforms[0] = durable
			batch := projectCreationBatch{ID: strings.Repeat("c", 48), Owner: a, State: "complete", RestartPromptEligible: true, Created: time.Now(), Expires: time.Now().Add(time.Hour), Items: []projectCreationItem{{State: "saved", Platform: "test", Spec: projectcreate.Spec{Name: "new-one"}}, {State: "saved", Platform: "test", Spec: projectcreate.Spec{Name: "new-two"}}}}
			if err := p.save(batch); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				p.deliverRestartPrompt(batch)
			}
			if len(durable.calls) != 1 || !strings.Contains(durable.calls[0].content, f.a.i18n.T("project_create_restart_confirm")) {
				t.Fatal("batch completion did not produce exactly one restart confirmation", durable.calls)
			}
			current, requested, err := p.restartChoice(batch.ID, a, confirm)
			if err != nil || requested != confirm {
				t.Fatal("restart choice was not persisted", err)
			}
			if _, requested, err = p.restartChoice(batch.ID, a, confirm); err != nil || requested {
				t.Fatal("old or repeated card repeated the restart", err)
			}
			if current.Items[0].State != "saved" || current.Items[1].State != "saved" {
				t.Fatal("restart choice discarded saved projects")
			}
			wrong := relaypeer.Owner{Project: "b", Platform: "test", User: "admin", Session: "test:b-chat:admin"}
			if _, _, err = p.restartChoice(batch.ID, wrong, true); err == nil {
				t.Fatal("another project acted on the restart prompt")
			}
			p.deliverRestartPrompt(batch)
			if len(durable.calls) != 1 {
				t.Fatal("an answered prompt was sent again")
			}
		})
	}
}
