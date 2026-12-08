package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayReceivedTask struct {
	ID      string           `json:"id"`
	Source  string           `json:"source"`
	Target  string           `json:"target"`
	Message string           `json:"message"`
	SHA256  string           `json:"sha256"`
	Inputs  []relaytask.File `json:"inputs"`
}

func (rm *RelayManager) receivedTask(project, session, id string) (*relaytask.Task, error) {
	if err := rm.ensureTasks(); err != nil {
		return nil, err
	}
	task, err := rm.tasks.Get(id)
	if err != nil {
		return nil, err
	}
	rm.mu.RLock()
	e := rm.engines[project]
	rm.mu.RUnlock()
	route := task.TargetRoute
	if task.TargetNode != rm.tasks.Node || route.Project != project || route.Session != session || session == "" || e == nil || !e.isAdmin(route.User) || e.relayCommandDisabled("bind", route.User) {
		return nil, errors.New("relay: received task is available only in its original authorized receiving project and chat; senders use relay query")
	}
	return task, nil
}

func (rm *RelayManager) ReceivedTask(project, session, id string) (relayReceivedTask, error) {
	task, err := rm.receivedTask(project, session, id)
	if err != nil {
		return relayReceivedTask{}, err
	}
	sum := sha256.Sum256([]byte(task.Message))
	return relayReceivedTask{ID: task.ID, Source: task.SourceProject + "@" + rm.peerDisplayName(task.SourceNode), Target: project, Message: task.Message, SHA256: hex.EncodeToString(sum[:]), Inputs: task.Inputs}, nil
}

func (rm *RelayManager) receivedInput(req relayFilesRequest) (any, error) {
	task, err := rm.receivedTask(req.Project, req.Session, req.Task)
	if err != nil {
		return nil, err
	}
	if err := rm.ensurePeers(); err != nil {
		return nil, err
	}
	for _, input := range task.Inputs {
		if input.ID != req.FileID {
			continue
		}
		owner := relayfiles.Owner{Node: task.SourceNode, Source: task.SourceProject, Target: task.TargetProject}
		meta, err := rm.files.Info(owner, input.ID)
		if err != nil {
			return nil, err
		}
		if meta.File != input || meta.Task != task.ID {
			return nil, errors.New("relay: input is not attached to this task")
		}
		if req.Operation == "input_info" {
			return shareFile(meta), nil
		}
		if req.Length != nil {
			return rm.files.ReadRange(owner, input.ID, req.Offset, *req.Length)
		}
		return rm.files.Read(owner, input.ID, req.Offset)
	}
	return nil, errors.New("relay: file_id is not an input of this received task")
}
