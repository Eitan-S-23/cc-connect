package core

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (s *APIServer) handleRelayTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.relay == nil {
		http.Error(w, "relay unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		From      string `json:"from"`
		Session   string `json:"session_key"`
		ID        string `json:"task_id"`
		Operation string `json:"operation"`
		Text      string `json:"text"`
		Reference string `json:"reference"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid task request", http.StatusBadRequest)
		return
	}
	var result any
	var err error
	switch req.Operation {
	case "review":
		err = s.relay.modelReview(req.From, req.Session, req.ID, req.Reference, req.Text)
		if err == nil {
			result = map[string]string{"status": "recorded", "task_id": req.ID, "review_id": req.Reference}
		}
	case "queue-add", "queue-list", "queue-pause", "queue-resume", "queue-first", "queue-remove":
		result, err = s.relay.queueCommand(req.Operation, req.From, req.Session, req.ID, req.Reference, req.Text)
	case "ask", "answer", "steer", "stop-tree", "reassign", "answer-status":
		result, err = s.relay.exchange(r.Context(), req.Operation, req.From, req.Session, req.ID, req.Reference, req.Text)
	case "received":
		result, err = s.relay.ReceivedTask(req.From, req.Session, req.ID)
	case "pending":
		result, err = s.relay.PendingTasks(req.From, req.Session)
	case "query":
		result, err = s.relay.QueryTask(req.From, req.Session, req.ID)
	case "stop":
		result, err = s.relay.StopTask(req.From, req.Session, req.ID)
		if task, ok := result.(*relaytask.Task); err == nil && ok && s.relay.taskOperationAllowed(task, "query") != nil {
			result = struct {
				ID    string `json:"id"`
				State string `json:"state"`
			}{task.ID, task.State}
		}
	case "ack":
		_, err = s.relay.QueryTask(req.From, req.Session, req.ID)
		if err == nil {
			err = s.relay.tasks.Update(req.ID, func(t *relaytask.Task) error {
				if !t.Terminal() || !t.SourceReceived {
					return errors.New("relay: a received terminal result is required before acknowledgement")
				}
				t.ModelRead = true
				return nil
			})
			if err == nil {
				result, err = s.relay.tasks.Get(req.ID)
			}
		}
	default:
		http.Error(w, "unknown operation", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	apiJSON(w, http.StatusOK, result)
}
