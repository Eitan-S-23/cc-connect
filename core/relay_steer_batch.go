package core

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func relayCardPage(args []string) int {
	if len(args) < 2 {
		return 0
	}
	page, _ := strconv.Atoi(args[1])
	return max(0, page)
}
func (e *Engine) followupNav(b *CardBuilder, action string, page, count, size int) *Card {
	if count == 0 {
		b.Note(e.i18n.T("relay_empty"))
	}
	base := "cmd:/relay manage " + action + " "
	if page > 0 {
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_previous"), base+strconv.Itoa(page-1)))
	}
	if (page+1)*size < count {
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_next"), base+strconv.Itoa(page+1)))
	}
	return b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), base+strconv.Itoa(page))).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
}
func (e *Engine) taskIdentity(task *relaytask.Task) string {
	return e.steerLabel(steerTarget{Task: task.ID, Ref: relayProjectRef{Project: task.TargetProject, Node: task.TargetNode}})
}
func (e *Engine) taskActions(b *CardBuilder, t *relaytask.Task, detail bool) {
	if detail && len(t.ReviewAudit) > 0 {
		last := t.ReviewAudit[len(t.ReviewAudit)-1]
		b.Note(e.i18n.Tf("relay_review_audit", last.Actor, last.Project, last.Conversation, last.Decision, last.GrantID))
	}
	if canReassign(t) {
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_mode_reassign"), "cmd:/relay manage task-reassign "+t.ID))
	}
	if detail && t.SourceRoute.ParentID != "" {
		if _, err := e.relayManager.QueryTask(e.name, t.SourceRoute.Session, t.SourceRoute.ParentID); err == nil {
			b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_parent"), "cmd:/relay manage task "+t.SourceRoute.ParentID))
		}
	}
	if (t.State == "running" || t.State == relayWaitingChildren) && !t.StopRequested {
		switch t.ReviewState {
		case "agent":
			b.Note(e.i18n.T("relay_review_agent"))
		case "user":
			b.Note(e.i18n.T("relay_review_human"))
		}
	}
	if t.State == "running" && !t.StopRequested {
		if t.Question != "" && t.QuestionID != "" {
			if detail {
				b.Note(t.Question)
			}
			b.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_mode_answer"), "cmd:/relay manage task-answer "+t.ID))
		}
		b.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_steer"), "cmd:/relay manage task-steer "+t.ID))
	}
	if !t.Terminal() && !t.StopRequested {
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_stop_task"), "cmd:/relay manage task-stop "+t.ID))
		if detail {
			b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_stop_tree"), "cmd:/relay manage task-stop-tree "+t.ID))
		}
	}
}
func (e *Engine) taskListCard(owner relaypeer.Owner, page int) (*Card, error) {
	tasks, err := e.ownedRelayTasks(owner)
	if err != nil {
		return nil, err
	}
	const size = 5
	page = min(page, max(0, (len(tasks)-1)/size))
	b := NewCard().Title(e.i18n.T("relay_tasks"), "blue")
	if slices.ContainsFunc(tasks, func(t relaytask.Task) bool { return t.State == "running" && !t.StopRequested }) {
		b.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_batch_steer"), "cmd:/relay manage task-steer"))
	}
	b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_queue"), "cmd:/relay manage queue"))
	for i := page * size; i < min(len(tasks), (page+1)*size); i++ {
		t := &tasks[i]
		b.Divider().Note(e.taskIdentity(t) + " · " + relayStateText(e.i18n, t.State))
		e.taskActions(b, t, false)
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_view_result"), "cmd:/relay manage task "+t.ID))
	}
	return e.followupNav(b, "tasks", page, len(tasks), size), nil
}
func (e *Engine) relayQueueCard(owner relaypeer.Owner, page int) (*Card, error) {
	items, err := e.relayManager.queueSnapshot()
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(item relayQueueItem) bool { return item.Owner != owner })
	const size = 4
	page = min(page, max(0, (len(items)-1)/size))
	b := NewCard().Title(e.i18n.T("relay_queue"), "blue").ButtonsEqual(DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks"))
	for i := page * size; i < min(len(items), (page+1)*size); i++ {
		item := items[i]
		status := MsgKey("relay_" + item.State)
		if item.State == "blocked" {
			status = "relay_queue_blocked"
		}
		b.Divider().Note(fmt.Sprintf("%d. %s · %s", i+1, e.steerLabel(item.Target), e.i18n.T(status)))
		edit := func(op string) {
			b.ButtonsEqual(DefaultBtn(e.i18n.T(MsgKey("relay_"+op)), "cmd:/relay manage queue-edit "+op+" "+item.ID))
		}
		if item.Message != "" {
			b.Note(item.Message)
		}
		switch item.State {
		case "queued":
			edit("pause")
			edit("first")
		case "paused":
			edit("resume")
			edit("first")
		}
		if item.State != "submitted" && item.State != "sending" {
			edit("remove")
		}
		id := item.Child
		if id == "" {
			id = item.Target.Task
		}
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_view_result"), "cmd:/relay manage task "+id))
	}
	return e.followupNav(b, "queue", page, len(items), size), nil
}
func (e *Engine) relayAgentsCard(owner relaypeer.Owner, page int) (*Card, error) {
	links := e.relayManager.selectionBindings(owner)
	tasks, err := e.ownedRelayTasks(owner)
	if err != nil {
		return nil, err
	}
	const size = 8
	page = min(page, max(0, (len(links)-1)/size))
	b := NewCard().Title(e.i18n.T("relay_agents"), "blue").ButtonsEqual(DefaultBtn(e.i18n.T("relay_bindings"), "cmd:/relay manage bindings"))
	for _, link := range links[page*size : min(len(links), (page+1)*size)] {
		ref := link.Target
		disabled := link.Remote != nil && link.Remote.Disabled
		if link.Local != nil {
			ref.Project = link.Key
			disabled = link.Local.Disabled
		}
		b.Divider().Note(e.projectRefLabel(ref))
		if disabled {
			b.Note(e.i18n.T("relay_paused"))
			continue
		}
		if link.Remote != nil {
			status := MsgRelayPeerOffline
			if e.relayManager.peers.Online(ref.Node) {
				status = MsgRelayPeerOnline
			}
			b.Note(e.i18n.T(status))
		}
		for i := range tasks {
			t := &tasks[i]
			if t.TargetNode == ref.Node && t.TargetProject == ref.Project && !t.Terminal() {
				b.ButtonsEqual(DefaultBtn(relayStateText(e.i18n, t.State), "cmd:/relay manage task "+t.ID))
			}
		}
	}
	return e.followupNav(b, "agents", page, len(links), size), nil
}
