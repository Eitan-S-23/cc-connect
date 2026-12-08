package core

type relayFilesRequest struct {
	Operation string   `json:"operation"`
	Project   string   `json:"project"`
	Session   string   `json:"session_key"`
	Task      string   `json:"task_id"`
	Path      string   `json:"path"`
	Target    string   `json:"target"`
	Share     string   `json:"share"`
	FileID    string   `json:"file_id"`
	Offset    int64    `json:"offset"`
	Length    *int64   `json:"length"`
	StartLine int      `json:"start_line"`
	FileIndex int      `json:"file_index"`
	EndLine   int      `json:"end_line"`
	Query     string   `json:"query"`
	Paths     []string `json:"paths"`
}
