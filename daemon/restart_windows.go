//go:build windows

package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"golang.org/x/sys/windows"
)

const restartTimeout = 90 * time.Second
const supervisorIdentityEnv = "CC_DAEMON_SUPERVISOR_IDENTITY"
const supervisorVersionEnv = "CC_DAEMON_SUPERVISOR_VERSION"
const supervisorHashEnv = "CC_DAEMON_SUPERVISOR_SHA256"
const supervisorConfigEnv = "CC_DAEMON_SUPERVISOR_CONFIG"
const restartTaskPathEnv = "CC_DAEMON_TASK_FULL_PATH"

var errRestartProcessChanged = errors.New("process identity changed")

type processIdentity struct {
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"`
}

type restartTask struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	Fingerprint  string `json:"fingerprint"`
	InstanceGUID string `json:"instance_guid,omitempty"`
}

type restartPlan struct {
	ID               string          `json:"id"`
	Config           string          `json:"config"`
	Binary           string          `json:"binary"`
	ControllerBinary string          `json:"controller_binary"`
	DataDir          string          `json:"data_dir"`
	Version          string          `json:"version"`
	SHA256           string          `json:"sha256"`
	Task             restartTask     `json:"task"`
	Main             processIdentity `json:"main"`
	Supervisor       processIdentity `json:"supervisor"`
	Created          time.Time       `json:"created"`
	Timeout          time.Duration   `json:"timeout"`
}

type restartReady struct {
	ID         string          `json:"id"`
	Version    string          `json:"version"`
	SHA256     string          `json:"sha256"`
	Main       processIdentity `json:"main"`
	Supervisor processIdentity `json:"supervisor"`
	Error      string          `json:"error,omitempty"`
}

func restartDirectory(config string) string {
	return filepath.Join(filepath.Dir(config), "."+filepath.Base(config)+".restart")
}

func restartProcessGone(err error) bool {
	return processGone(err) || errors.Is(err, errRestartProcessChanged)
}

func identifyProcess(pid uint32) (processIdentity, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return processIdentity{}, err
	}
	defer windows.CloseHandle(h)
	var created, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exit, &kernel, &user); err != nil {
		return processIdentity{}, err
	}
	return processIdentity{PID: pid, Created: uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)}, nil
}

func openIdentifiedProcess(identity processIdentity) (windows.Handle, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, identity.PID)
	if err != nil {
		return 0, err
	}
	var created, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exit, &kernel, &user); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	if uint64(created.HighDateTime)<<32|uint64(created.LowDateTime) != identity.Created {
		windows.CloseHandle(h)
		return 0, fmt.Errorf("%w (PID %d)", errRestartProcessChanged, identity.PID)
	}
	return h, nil
}

func processExited(handle windows.Handle) bool {
	status, err := windows.WaitForSingleObject(handle, 0)
	return err == nil && status == windows.WAIT_OBJECT_0
}

func currentSupervisor(config, version, digest string) (processIdentity, error) {
	var identity processIdentity
	if err := json.Unmarshal([]byte(os.Getenv(supervisorIdentityEnv)), &identity); err != nil || identity.PID == 0 {
		return identity, fmt.Errorf("legacy supervisor: a complete scheduled-task restart is required before managed restart/update")
	}
	abs, err := filepath.Abs(config)
	if err != nil {
		return identity, err
	}
	if !strings.EqualFold(filepath.Clean(abs), os.Getenv(supervisorConfigEnv)) {
		return identity, fmt.Errorf("supervisor configuration does not match this instance")
	}
	if version != "" && normalizeRestartVersion(version) != normalizeRestartVersion(os.Getenv(supervisorVersionEnv)) {
		return identity, fmt.Errorf("supervisor version %s differs from main process %s; complete scheduled-task restart required", os.Getenv(supervisorVersionEnv), version)
	}
	if digest != "" && digest != os.Getenv(supervisorHashEnv) {
		return identity, fmt.Errorf("supervisor executable differs from main process; complete scheduled-task restart required")
	}
	h, err := openIdentifiedProcess(identity)
	if err != nil {
		return identity, err
	}
	defer windows.CloseHandle(h)
	if processExited(h) {
		return identity, fmt.Errorf("supervisor already exited")
	}
	return identity, nil
}

func normalizeRestartVersion(s string) string { return strings.TrimPrefix(s, "fork-") }

// ValidateRestart fails before downloading/installing if this process cannot
// safely hand off to an independent controller. Never stop an unbound task.
func ValidateRestart(config string) error {
	if os.Getenv(supervisedProcessEnv) == "" {
		return nil
	}
	supervisor, err := currentSupervisor(config, "", "")
	if err != nil {
		return err
	}
	dir := restartDirectory(config)
	if _, err := os.Stat(dir); err == nil {
		var result restartResult
		if err := readRestartJSON(filepath.Join(dir, "result.json"), &result); err != nil {
			return fmt.Errorf("another restart is pending; inspect %s", dir)
		}
	}
	_, err = findRestartTask(uint32(os.Getpid()), supervisor.PID)
	return err
}

func taskFromLaunchPath(fullPath string) (restartTask, error) {
	if fullPath == "" {
		return restartTask{}, fmt.Errorf("scheduled task is not bound; set %s to the exact task path in its launcher and perform an authorized complete task restart", restartTaskPathEnv)
	}
	if !strings.HasPrefix(fullPath, `\`) || strings.ContainsAny(fullPath, "\x00\r\n/<>:\"|?*") {
		return restartTask{}, fmt.Errorf("invalid %s: expected an absolute Task Scheduler path", restartTaskPathEnv)
	}
	for _, part := range strings.Split(fullPath[1:], `\`) {
		if part == "" || part == "." || part == ".." || strings.TrimSpace(part) != part {
			return restartTask{}, fmt.Errorf("invalid %s: invalid task folder or name", restartTaskPathEnv)
		}
	}
	i := strings.LastIndex(fullPath, `\`)
	return restartTask{Path: fullPath[:i+1], Name: fullPath[i+1:]}, nil
}

func taskLookupScript(path, name string) string {
	folder := strings.TrimSuffix(path, `\`)
	if folder == "" {
		folder = `\`
	}
	return fmt.Sprintf(`
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
$scheduler = New-Object -ComObject Schedule.Service
$scheduler.Connect()
$task = $scheduler.GetFolder(%s).GetTask(%s)
`, powerShellLiteral(folder), powerShellLiteral(name))
}

// Task matching uses the running ancestor's actual command arguments. It works
// with Python launchers as well as PowerShell; it does not rewrite their actions.
func findRestartTask(pid, supervisorPID uint32) (restartTask, error) {
	bound, err := taskFromLaunchPath(os.Getenv(restartTaskPathEnv))
	if err != nil {
		return restartTask{}, err
	}
	script := taskLookupScript(bound.Path, bound.Name) + fmt.Sprintf(`
$instances = $task.GetInstances(0)
if ($task.State -ne 4 -or $instances.Count -ne 1) { throw 'The bound task must have exactly one running instance' }
$instanceGUID = [string]$instances.Item(1).InstanceGuid
$definition = [xml]$task.Xml
$actions = @($definition.Task.Actions.ChildNodes | Where-Object NodeType -eq 'Element')
if ($actions.Count -ne 1 -or $actions[0].LocalName -ne 'Exec') { throw 'The bound task must have exactly one executable action' }
$action = $actions[0]
$ancestors = @()
$next = %d
$seen = @{}
$created = [DateTime]::MaxValue
while ($next -gt 0 -and -not $seen.ContainsKey($next) -and $ancestors.Count -lt 64) {
 $seen[$next] = $true
 $p = Get-CimInstance Win32_Process -Filter "ProcessId = $next"
 if ($null -eq $p -or $p.CreationDate -gt $created) { break }
 $created = $p.CreationDate
 $ancestors += @{ pid=[int]$p.ProcessId; executable=$p.ExecutablePath; command=$p.CommandLine }
 $next = [int]$p.ParentProcessId
}
@{ ancestors=$ancestors; execute=[string]$action.Command; arguments=[string]$action.Arguments; definition=[string]$task.Xml; instance_guid=$instanceGUID } | ConvertTo-Json -Depth 5 -Compress
`, pid)
	out, err := runPowerShell(script)
	if err != nil {
		return restartTask{}, fmt.Errorf("query bound scheduled task %s%s: %w: %s", bound.Path, bound.Name, err, out)
	}
	var snapshot struct {
		Ancestors []struct {
			PID        uint32 `json:"pid"`
			Executable string `json:"executable"`
			Command    string `json:"command"`
		} `json:"ancestors"`
		Execute      string `json:"execute"`
		Arguments    string `json:"arguments"`
		Definition   string `json:"definition"`
		InstanceGUID string `json:"instance_guid"`
	}
	if err := json.Unmarshal([]byte(out), &snapshot); err != nil {
		return restartTask{}, fmt.Errorf("decode scheduled-task binding: %w", err)
	}
	if snapshot.Definition == "" || snapshot.Execute == "" {
		return restartTask{}, fmt.Errorf("bound scheduled task has no readable executable action")
	}
	if _, err := windows.GUIDFromString(snapshot.InstanceGUID); err != nil {
		return restartTask{}, fmt.Errorf("bound scheduled task has no valid running instance identity")
	}
	sawSupervisor := false
	for _, ancestor := range snapshot.Ancestors {
		sawSupervisor = sawSupervisor || ancestor.PID == supervisorPID
		if sawSupervisor && taskActionMatches(snapshot.Execute, snapshot.Arguments, ancestor.Executable, ancestor.Command) {
			if err := verifySingleTaskSupervisor(ancestor.PID, supervisorPID); err != nil {
				return restartTask{}, err
			}
			bound.Fingerprint = hashTaskDefinition(snapshot.Definition)
			bound.InstanceGUID = snapshot.InstanceGUID
			return bound, nil
		}
	}
	return restartTask{}, fmt.Errorf("bound scheduled task action does not match this supervisor's live ancestry")
}

func taskActionMatches(execute, arguments, executable, command string) bool {
	execute = strings.Trim(execute, `"`)
	if filepath.IsAbs(execute) {
		if !strings.EqualFold(filepath.Clean(execute), filepath.Clean(executable)) {
			return false
		}
	} else if !strings.EqualFold(execute, filepath.Base(executable)) {
		return false
	}
	expected, err := windows.DecomposeCommandLine("task " + arguments)
	if err != nil {
		return false
	}
	actual, err := windows.DecomposeCommandLine(command)
	if err != nil || len(actual) == 0 || len(actual) != len(expected) {
		return false
	}
	for i := 1; i < len(actual); i++ {
		if actual[i] != expected[i] {
			return false
		}
	}
	return true
}

func verifySingleTaskSupervisor(launcherPID, supervisorPID uint32) error {
	// Only inspect the matched action's subtree. A shared launcher is unsafe.
	out, err := runPowerShell(fmt.Sprintf(`
$queue = [Collections.Generic.Queue[int]]::new()
$queue.Enqueue(%d)
$seen = @{}
$supervisors = @()
while ($queue.Count -gt 0) {
 $id = $queue.Dequeue()
 if ($seen.ContainsKey($id)) { continue }
 if ($seen.Count -ge 512) { throw 'Bound task process tree exceeded verification limit' }
 $seen[$id] = $true
 $p = Get-CimInstance Win32_Process -Filter "ProcessId = $id"
 if ($null -eq $p) { continue }
 if ($p.CommandLine -match '(?:^|\s)_daemon-supervise(?:\s|$)') { $supervisors += $id; continue }
 foreach ($child in (Get-CimInstance Win32_Process -Filter "ParentProcessId = $id")) {
  if ($child.CreationDate -ge $p.CreationDate) { $queue.Enqueue([int]$child.ProcessId) }
 }
}
ConvertTo-Json -InputObject @($supervisors) -Compress
`, launcherPID))
	if err != nil {
		return fmt.Errorf("verify bound scheduled task owner: %w: %s", err, out)
	}
	var supervisors []uint32
	if json.Unmarshal([]byte(out), &supervisors) != nil || len(supervisors) != 1 || supervisors[0] != supervisorPID {
		return fmt.Errorf("bound scheduled task does not exclusively own this supervisor")
	}
	return nil
}

func hashTaskDefinition(definition string) string {
	hash := sha256.Sum256([]byte(strings.TrimSpace(definition)))
	return hex.EncodeToString(hash[:])
}

func taskFingerprint(path, name string) (string, error) {
	out, err := runPowerShell(taskLookupScript(path, name) + "[string]$task.Xml")
	if err != nil {
		return "", fmt.Errorf("read bound scheduled-task definition: %w: %s", err, out)
	}
	if out == "" {
		return "", fmt.Errorf("bound scheduled-task definition is empty")
	}
	return hashTaskDefinition(out), nil
}

func checkRestartTask(task restartTask) error {
	fingerprint, err := taskFingerprint(task.Path, task.Name)
	if err != nil {
		return err
	}
	if fingerprint != task.Fingerprint {
		return fmt.Errorf("scheduled-task definition changed during restart; refusing to operate on it")
	}
	return nil
}

func boundTaskOperation(task restartTask, operation string) (string, error) {
	return runPowerShell(taskLookupScript(task.Path, task.Name) + fmt.Sprintf(`
$sha = [Security.Cryptography.SHA256]::Create()
$hash = $sha.ComputeHash([Text.Encoding]::UTF8.GetBytes(([string]$task.Xml).Trim()))
if ([BitConverter]::ToString($hash).Replace('-', '') -ine %s) {
 throw 'scheduled-task definition changed during restart; refusing to operate on it'
}
%s
`, powerShellLiteral(task.Fingerprint), operation))
}

func PrepareRestart(config, dataDir, binary, version string) (*PreparedRestart, error) {
	if os.Getenv(supervisedProcessEnv) == "" {
		return nil, nil
	}
	config, err := filepath.Abs(config)
	if err != nil {
		return nil, err
	}
	dataDir, err = filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	supervisor, err := currentSupervisor(config, "", "")
	if err != nil {
		return nil, err
	}
	main, err := identifyProcess(uint32(os.Getpid()))
	if err != nil {
		return nil, err
	}
	task, err := findRestartTask(main.PID, supervisor.PID)
	if err != nil {
		return nil, err
	}
	digest, err := core.ExecutableSHA256(binary)
	if err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	plan := restartPlan{ID: hex.EncodeToString(nonce[:]), Config: config, DataDir: dataDir, Binary: binary, Version: version, SHA256: digest, Task: task, Main: main, Supervisor: supervisor, Created: time.Now().UTC(), Timeout: restartTimeout}
	plan.ControllerBinary = binary
	if tx, err := core.PendingUpdate(binary); err != nil {
		return nil, err
	} else if tx != nil {
		backupSHA, err := core.ExecutableSHA256(tx.Backup())
		if err != nil {
			return nil, err
		}
		if backupSHA != tx.PreviousSHA256 {
			return nil, fmt.Errorf("restart controller backup checksum mismatch")
		}
		plan.ControllerBinary = tx.Backup()
		// A manual /restart can be retrying an already installed update after
		// controller preparation failed. The receipt owns the target version.
		if tx.Version != "" {
			plan.Version = tx.Version
		}
	}
	dir := restartDirectory(config)
	if err := core.CheckUpdatePath(dir); err != nil {
		return nil, err
	}
	if err := clearCompletedRestart(dir); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("another restart is pending or its directory is unavailable: %w", err)
	}
	plan.Created = time.Now().UTC()
	planPath := filepath.Join(dir, "plan.json")
	if err := writeRestartJSON(planPath, plan); err != nil {
		return nil, err
	}
	if err := launchRestartController(plan, planPath); err != nil {
		_ = writeRestartJSON(filepath.Join(dir, "result.json"), restartResult{ID: plan.ID, Error: err.Error()})
		return nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var result restartResult
		if readRestartJSON(filepath.Join(dir, "result.json"), &result) == nil {
			return nil, fmt.Errorf("restart controller: %s", result.Error)
		}
		if readRestartJSON(filepath.Join(dir, "armed.json"), &result) == nil && result.ID == plan.ID {
			return &PreparedRestart{directory: dir, id: plan.ID}, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	// No shutdown-ready record is written on failure. The controller times out
	// without stopping the task, so business processing can continue safely.
	return nil, fmt.Errorf("restart controller did not acknowledge within 30s; running instance retained")
}

func controllerTaskName(id string) string { return "cc-connect-restart-" + id }

func launchRestartController(plan restartPlan, path string) error {
	args := windows.ComposeCommandLine([]string{"_daemon-restart-controller", path})
	_, err := runPowerShell(fmt.Sprintf(`
$identity=[Security.Principal.WindowsIdentity]::GetCurrent()
$sid=$identity.User.Value
$kind='Interactive'
if ($sid -in @('S-1-5-18','S-1-5-19','S-1-5-20')) { $kind='ServiceAccount' }
$principal=New-ScheduledTaskPrincipal -UserId $sid -LogonType $kind -RunLevel Highest
$action=New-ScheduledTaskAction -Execute %s -Argument %s
$settings=New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Minutes 10) -MultipleInstances IgnoreNew -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskPath '\' -TaskName %s -Action $action -Principal $principal -Settings $settings | Out-Null
`, powerShellLiteral(plan.ControllerBinary), powerShellLiteral(args), powerShellLiteral(controllerTaskName(plan.ID))) +
		taskLookupScript(`\`, controllerTaskName(plan.ID)) + "$null = $task.Run($null)")
	if err != nil {
		return fmt.Errorf("launch independent restart task: %w", err)
	}
	return nil
}

func clearCompletedRestart(dir string) error {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	var result restartResult
	if err := readRestartJSON(filepath.Join(dir, "result.json"), &result); err != nil {
		return fmt.Errorf("unresolved restart metadata at %s: %w", dir, err)
	}
	var coordinator processIdentity
	if err := readRestartJSON(filepath.Join(dir, "controller.json"), &coordinator); err == nil {
		if h, err := openIdentifiedProcess(coordinator); err == nil {
			defer windows.CloseHandle(h)
			if !processExited(h) {
				status, err := windows.WaitForSingleObject(h, 30000)
				if err != nil || status != windows.WAIT_OBJECT_0 {
					return fmt.Errorf("previous restart controller is still running")
				}
			}
		} else if !restartProcessGone(err) {
			return fmt.Errorf("cannot verify previous controller exit: %w", err)
		}
	}
	allowed := map[string]bool{"plan.json": true, "armed.json": true, "shutdown-ready.json": true, "ready.json": true, "result.json": true, "controller.json": true, "startup.json": true}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !allowed[e.Name()] || e.IsDir() {
			return fmt.Errorf("unexpected restart artifact: %s", e.Name())
		}
		if err := core.CheckUpdatePath(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	for _, e := range entries {
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return os.Remove(dir)
}

// ConfirmRestartReady is called after all engine state is restored. The main
// process only reports success after the independent controller commits.
func ConfirmRestartReady(config, version, digest string) error {
	if os.Getenv(supervisedProcessEnv) == "" {
		binary, err := os.Executable()
		if err != nil {
			return err
		}
		tx, err := core.PendingUpdate(binary)
		if err != nil || tx == nil {
			return err
		}
		if normalizeRestartVersion(tx.Version) != normalizeRestartVersion(version) {
			return fmt.Errorf("installed version differs from running version")
		}
		return core.ActivateUpdate(binary, digest)
	}
	supervisor, err := currentSupervisor(config, version, digest)
	dir := restartDirectory(config)
	var plan restartPlan
	readErr := readRestartJSON(filepath.Join(dir, "plan.json"), &plan)
	if os.IsNotExist(readErr) {
		if err != nil {
			return err
		}
		return activateRunningUpdate(version, digest)
	}
	if readErr != nil {
		return readErr
	}
	var previous restartResult
	if readRestartJSON(filepath.Join(dir, "result.json"), &previous) == nil {
		if previous.ID != plan.ID {
			return fmt.Errorf("restart result does not belong to the current plan")
		}
		if previous.Error != "" {
			failure := fmt.Errorf("previous restart failed: %s; %s", previous.Error, previous.Rollback)
			if err != nil || !matchesUpgradeImage(plan, version, digest) {
				return failure
			}
			if recoveryErr := activateRecoveredUpgrade(config, version, digest, supervisor, plan); recoveryErr != nil {
				return fmt.Errorf("%w; upgrade recovery not verified: %w", failure, recoveryErr)
			}
			return nil
		}
		if err != nil {
			return err
		}
		return activateRunningUpdate(version, digest)
	}
	main, idErr := identifyProcess(uint32(os.Getpid()))
	if idErr != nil {
		return idErr
	}
	ready := restartReady{ID: plan.ID, Version: version, SHA256: digest, Main: main, Supervisor: supervisor}
	if err != nil {
		ready.Error = err.Error()
	}
	if err := writeRestartJSON(filepath.Join(dir, "ready.json"), ready); err != nil {
		return err
	}
	deadline := plan.Created.Add(plan.Timeout * 2)
	if isUpgradeRestart(plan) {
		deadline = deadline.Add(plan.Timeout)
	}
	for time.Now().Before(deadline) {
		var result restartResult
		if readRestartJSON(filepath.Join(dir, "result.json"), &result) == nil && result.ID == plan.ID {
			if result.Error != "" {
				return fmt.Errorf("restart was not activated: %s (%s)", result.Error, result.Rollback)
			}
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("restart activation confirmation timed out")
}

func isUpgradeRestart(plan restartPlan) bool {
	return plan.ControllerBinary != "" && !strings.EqualFold(filepath.Clean(plan.ControllerBinary), filepath.Clean(plan.Binary))
}

func matchesUpgradeImage(plan restartPlan, version, digest string) bool {
	version = normalizeRestartVersion(version)
	return isUpgradeRestart(plan) && version != "" && version == normalizeRestartVersion(plan.Version) && digest != "" && digest == plan.SHA256
}

func activateRecoveredUpgrade(config, version, digest string, supervisor processIdentity, plan restartPlan) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	main, err := identifyProcess(uint32(os.Getpid()))
	if err != nil {
		return err
	}
	if err := verifyRecoveredUpgrade(plan, config, binary, version, digest, main, supervisor); err != nil {
		return err
	}
	var coordinator processIdentity
	if err := readRestartJSON(filepath.Join(restartDirectory(config), "controller.json"), &coordinator); err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, old := range []processIdentity{plan.Main, plan.Supervisor, coordinator} {
		if old.PID == 0 {
			continue
		}
		h, err := openIdentifiedProcess(old)
		if err != nil {
			if !restartProcessGone(err) {
				return err
			}
			continue
		}
		exited := processExited(h)
		windows.CloseHandle(h)
		if !exited {
			return fmt.Errorf("old update process %d is still running", old.PID)
		}
	}
	task, err := findRestartTask(main.PID, supervisor.PID)
	if err != nil {
		return err
	}
	if !strings.EqualFold(task.Path, plan.Task.Path) || !strings.EqualFold(task.Name, plan.Task.Name) || task.Fingerprint != plan.Task.Fingerprint || strings.EqualFold(task.InstanceGUID, plan.Task.InstanceGUID) {
		return fmt.Errorf("running scheduled task does not match the recovered upgrade")
	}
	tx, err := core.PendingUpdate(binary)
	if err != nil || tx == nil {
		return err
	}
	if tx.State != "installed" || !strings.EqualFold(filepath.Clean(plan.ControllerBinary), filepath.Clean(tx.Backup())) ||
		normalizeRestartVersion(tx.Version) != normalizeRestartVersion(version) || tx.SHA256 != digest {
		return fmt.Errorf("pending update receipt does not match the recovered task")
	}
	return core.ActivateUpdate(binary, digest)
}

func verifyRecoveredUpgrade(plan restartPlan, config, binary, version, digest string, main, supervisor processIdentity) error {
	if !matchesUpgradeImage(plan, version, digest) || !strings.EqualFold(filepath.Clean(config), filepath.Clean(plan.Config)) || !strings.EqualFold(filepath.Clean(binary), filepath.Clean(plan.Binary)) ||
		main.PID == 0 || supervisor.PID == 0 || main == supervisor || main == plan.Main || main == plan.Supervisor || supervisor == plan.Main || supervisor == plan.Supervisor {
		return fmt.Errorf("running instance does not match the recovered upgrade")
	}
	return nil
}

func activateRunningUpdate(version, digest string) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	tx, err := core.PendingUpdate(binary)
	if err != nil || tx == nil {
		return err
	}
	if normalizeRestartVersion(version) != normalizeRestartVersion(tx.Version) {
		return fmt.Errorf("running version does not match installed transaction")
	}
	return core.ActivateUpdate(binary, digest)
}

func RunRestartController(path string) (resultErr error) {
	if !currentProcessElevated() {
		return fmt.Errorf("restart controller requires the current instance's elevated identity")
	}
	var plan restartPlan
	if err := readRestartJSON(path, &plan); err != nil {
		return err
	}
	dir := restartDirectory(plan.Config)
	if filepath.Clean(path) != filepath.Join(dir, "plan.json") || len(plan.ID) != 32 || plan.Timeout < time.Second || plan.Timeout > 5*time.Minute || time.Since(plan.Created) > plan.Timeout {
		return fmt.Errorf("invalid or expired restart plan")
	}
	defer func() {
		_, _ = runPowerShell(fmt.Sprintf(`
$scheduler = New-Object -ComObject Schedule.Service
$scheduler.Connect()
$scheduler.GetFolder('\').DeleteTask(%s, 0)
`, powerShellLiteral(controllerTaskName(plan.ID))))
	}()
	result := restartResult{ID: plan.ID}
	defer func() {
		if resultErr != nil {
			result.Error = resultErr.Error()
		}
		if err := writeRestartJSON(filepath.Join(dir, "result.json"), result); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	identity, err := identifyProcess(uint32(os.Getpid()))
	if err != nil {
		return err
	}
	if err := writeRestartJSON(filepath.Join(dir, "controller.json"), identity); err != nil {
		return err
	}
	main, err := openIdentifiedProcess(plan.Main)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(main)
	supervisor, err := openIdentifiedProcess(plan.Supervisor)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(supervisor)
	if err := checkRestartTask(plan.Task); err != nil {
		return err
	}
	if err := writeRestartJSON(filepath.Join(dir, "armed.json"), restartResult{ID: plan.ID}); err != nil {
		return err
	}
	deadline := plan.Created.Add(plan.Timeout)
	for {
		var shutdown restartResult
		if readRestartJSON(filepath.Join(dir, "shutdown-ready.json"), &shutdown) == nil && shutdown.ID == plan.ID {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("business shutdown did not commit before timeout; original task retained")
		}
		time.Sleep(50 * time.Millisecond)
	}
	stopDeadline := deadline
	if isUpgradeRestart(plan) {
		stopDeadline = time.Now().Add(plan.Timeout)
	}
	if err := stopBoundTask(plan.Task, []windows.Handle{main, supervisor}, stopDeadline); err != nil {
		return err
	}
	replacementGUID, err := startBoundTask(plan.Task)
	if err != nil {
		result.Rollback = rollbackRestart(plan, replacementGUID)
		return err
	}
	ready, err := waitRestartReady(plan, time.Now().Add(plan.Timeout))
	if err != nil {
		result.Rollback = rollbackRestart(plan, replacementGUID)
		return err
	}
	if err := core.ActivateUpdate(plan.Binary, ready.SHA256); err != nil {
		result.Rollback = rollbackRestart(plan, replacementGUID)
		return err
	}
	return nil
}

func stopBoundTask(task restartTask, handles []windows.Handle, deadline time.Time) error {
	if err := checkRestartTask(task); err != nil {
		return err
	}
	if _, err := windows.GUIDFromString(task.InstanceGUID); err != nil {
		return fmt.Errorf("scheduled-task restart lacks a valid running instance identity")
	}
	return stopTaskInstance(task, task.InstanceGUID, handles, deadline)
}

func stopTaskInstance(task restartTask, instanceGUID string, handles []windows.Handle, deadline time.Time) error {
	expected := powerShellLiteral(instanceGUID)
	// A retiring supervisor can end its launcher before or during Stop.
	out, err := boundTaskOperation(task, fmt.Sprintf(`
$instances = $task.GetInstances(0)
if ($instances.Count -eq 0 -and $task.State -in @(1, 3)) { return }
if ($instances.Count -ne 1) { throw 'The bound task must have exactly one running instance' }
$instance = $instances.Item(1)
if (%s -eq '' -or [string]$instance.InstanceGuid -ine %s) { throw 'The bound scheduled-task instance changed during restart' }
try { $instance.Stop() } catch {
 if ($task.GetInstances(0).Count -ne 0 -or $task.State -notin @(1, 3)) { throw }
}
`, expected, expected))
	if err != nil {
		return fmt.Errorf("stop current scheduled task: %w: %s", err, out)
	}
	state := "unknown"
	exited := 0
	for time.Now().Before(deadline) {
		exited = 0
		for _, h := range handles {
			if processExited(h) {
				exited++
			}
		}
		state, err = boundTaskOperation(task, fmt.Sprintf(`
$instances = $task.GetInstances(0)
if ($instances.Count -gt 1 -or ($instances.Count -eq 1 -and (%s -eq '' -or [string]$instances.Item(1).InstanceGuid -ine %s))) {
 throw 'The bound scheduled-task instance changed during restart'
}
if ($instances.Count -eq 0 -and $task.State -in @(1, 3)) { 'Stopped' } else { 'Running' }
`, expected, expected))
		if err != nil {
			return fmt.Errorf("check stopped scheduled task: %w: %s", err, state)
		}
		if exited == len(handles) && state == "Stopped" {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("stop timeout: old task/processes did not exit; replacement not started (task=%s, exited processes=%d/%d)", state, exited, len(handles))
}

func startBoundTask(task restartTask) (string, error) {
	if err := checkRestartTask(task); err != nil {
		return "", err
	}
	out, err := boundTaskOperation(task, `
if ($task.State -ne 3 -or $task.GetInstances(0).Count -ne 0) { throw 'The bound task is not ready to start' }
$instance = $task.Run($null)
[string]$instance.InstanceGuid
`)
	if err != nil {
		return "", fmt.Errorf("start current scheduled task: %w: %s", err, out)
	}
	if id, err := windows.GUIDFromString(out); err != nil || id == (windows.GUID{}) || strings.EqualFold(out, task.InstanceGUID) {
		return "", fmt.Errorf("start current scheduled task: no valid replacement instance identity")
	}
	return out, nil
}

func waitRestartReady(plan restartPlan, deadline time.Time) (*restartReady, error) {
	for time.Now().Before(deadline) {
		var ready restartReady
		if readRestartJSON(filepath.Join(restartDirectory(plan.Config), "ready.json"), &ready) == nil && ready.ID == plan.ID {
			if ready.Error != "" {
				return nil, errors.New(ready.Error)
			}
			if normalizeRestartVersion(ready.Version) != normalizeRestartVersion(plan.Version) || ready.SHA256 != plan.SHA256 || ready.Main == plan.Main || ready.Supervisor == plan.Supervisor {
				return nil, fmt.Errorf("new instance version, executable or process identity mismatch")
			}
			for _, id := range []processIdentity{ready.Main, ready.Supervisor} {
				h, err := openIdentifiedProcess(id)
				if err != nil {
					return nil, err
				}
				exited := processExited(h)
				windows.CloseHandle(h)
				if exited {
					return nil, fmt.Errorf("new instance exited before activation")
				}
			}
			return &ready, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("new instance readiness timed out")
}

func rollbackRestart(plan restartPlan, replacementGUID string) string {
	// Readiness records carry PID plus creation time, never an unverified PID.
	var ready restartReady
	var handles []windows.Handle
	if readRestartJSON(filepath.Join(restartDirectory(plan.Config), "ready.json"), &ready) == nil && ready.ID == plan.ID {
		for _, id := range []processIdentity{ready.Main, ready.Supervisor} {
			if h, err := openIdentifiedProcess(id); err == nil {
				handles = append(handles, h)
				defer windows.CloseHandle(h)
			} else if !restartProcessGone(err) {
				return "rollback not attempted: cannot verify replacement process: " + err.Error()
			}
		}
	}
	var started processIdentity
	if readRestartJSON(filepath.Join(restartDirectory(plan.Config), "startup.json"), &started) == nil {
		if h, err := openIdentifiedProcess(started); err == nil {
			handles = append(handles, h)
			defer windows.CloseHandle(h)
		} else if !restartProcessGone(err) {
			return "rollback not attempted: cannot verify replacement supervisor: " + err.Error()
		}
	}
	// A failed launch may have exited already. Never stop another instance,
	// including one started by a trigger or operator since the handoff.
	if err := stopTaskInstance(plan.Task, replacementGUID, handles, time.Now().Add(plan.Timeout)); err != nil {
		return "rollback not attempted: " + err.Error()
	}
	tx, err := core.PendingUpdate(plan.Binary)
	if err != nil {
		return "rollback inspection failed: " + err.Error()
	}
	if tx == nil {
		return "restart failed; no update transaction to roll back"
	}
	if err := core.RollbackUpdate(plan.Binary); err != nil {
		return "rollback failed: " + err.Error()
	}
	notifyErr := recordRollbackNotification(plan)
	if _, err := startBoundTask(plan.Task); err != nil {
		return "binary restored; old instance start failed: " + errors.Join(err, notifyErr).Error()
	}
	result := "previous binary restored and original task started; inspect its health before retrying"
	if notifyErr != nil {
		result += "; " + notifyErr.Error()
	}
	return result
}

func recordRollbackNotification(plan restartPlan) error {
	// Transaction-based rollback is created by a version that already supports
	// failed-activation notifications. Preserve the destination and report failure
	// when the previous executable reconnects; never leave a generic success.
	notifyPath := filepath.Join(plan.DataDir, "run", "restart_notify")
	if err := core.CheckUpdatePath(notifyPath); err != nil {
		return fmt.Errorf("rollback notification path rejected: %w", err)
	}
	if data, err := os.ReadFile(notifyPath); err == nil {
		var notify core.RestartRequest
		if err := json.Unmarshal(data, &notify); err != nil {
			return fmt.Errorf("invalid restart notification: %w", err)
		}
		notify.Error = fmt.Sprintf("update to %s did not activate; previous executable restored", plan.Version)
		if err := core.SaveRestartNotify(plan.DataDir, notify); err != nil {
			return fmt.Errorf("rollback notification could not be saved: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("rollback notification could not be read: %w", err)
	}
	return nil
}

func supervisorRestartEnvironment(cfg SupervisorConfig) (map[string]string, error) {
	id, err := identifyProcess(uint32(os.Getpid()))
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	digest, err := core.ExecutableSHA256(cfg.BinaryPath)
	if err != nil {
		return nil, err
	}
	return map[string]string{supervisorIdentityEnv: string(data), supervisorVersionEnv: cfg.Version, supervisorHashEnv: digest, supervisorConfigEnv: cfg.ConfigPath,
		restartTaskPathEnv: os.Getenv(restartTaskPathEnv)}, nil
}

// Kept separate for tests that need a supervised child without an installed task.
func Supervised() bool { return os.Getenv(supervisedProcessEnv) != "" }

func recordSupervisorStartup(cfg SupervisorConfig) error {
	dir := restartDirectory(cfg.ConfigPath)
	var plan restartPlan
	if err := readRestartJSON(filepath.Join(dir, "plan.json"), &plan); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	var result restartResult
	if readRestartJSON(filepath.Join(dir, "result.json"), &result) == nil {
		return nil
	}
	id, err := identifyProcess(uint32(os.Getpid()))
	if err != nil {
		return err
	}
	if id == plan.Supervisor {
		return fmt.Errorf("old supervisor cannot satisfy restart startup")
	}
	return writeRestartJSON(filepath.Join(dir, "startup.json"), id)
}

func waitForCommittedRestart(cfg SupervisorConfig) (bool, error) {
	dir := restartDirectory(cfg.ConfigPath)
	var plan restartPlan
	if err := readRestartJSON(filepath.Join(dir, "plan.json"), &plan); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	id, err := identifyProcess(uint32(os.Getpid()))
	if err != nil {
		return false, err
	}
	if plan.Supervisor != id {
		return false, nil
	}
	var ready restartResult
	if readRestartJSON(filepath.Join(dir, "shutdown-ready.json"), &ready) != nil || ready.ID != plan.ID {
		return false, nil
	}
	// The controller cannot finish until this supervisor exits, even if
	// Task Scheduler reports the launcher stopped.
	return true, nil
}
