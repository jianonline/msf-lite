package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type ServiceManager struct {
	app   *App
	mu    sync.Mutex
	procs map[string]*exec.Cmd
	// restart bookkeeping: one auto-restart loop per service, plus how long
	// the previous instance stayed alive so crash loops back off instead of
	// spinning.
	restartLoops map[string]bool
	startedAt    map[string]time.Time
	lastBackoff  map[string]time.Duration
	// deliberateStop marks services being stopped on purpose (Stop/Restart/
	// StopAll).  StopAll stops without flipping the persisted desired state,
	// so the waiter cannot rely on "desired" alone to tell an accidental
	// death from an intentional one.
	deliberateStop map[string]bool
	stabilizing    map[string]int
	shuttingDown   bool
}

// autoRestart timing: wait before the first revival attempt, the ceiling for
// exponential backoff, and the uptime a process must reach for its backoff to
// reset (a process that survived this long and then died is a fresh incident,
// not a crash loop).
const (
	autoRestartInitialBackoff = time.Second
	autoRestartMaxBackoff     = time.Minute
	autoRestartStableUptime   = 2 * time.Minute

	// Proxy core startup watchdog: allow 10s stabilization window, probe every
	// 1s, and require 3 consecutive failed probes before rolling back to the
	// previous proxy core so a single slow health check never triggers a
	// false-positive rollback.
	proxyCoreStartupWatchWindow   = 10 * time.Second
	proxyCoreStartupProbeInterval = time.Second
	proxyCoreStartupMaxFailures   = 3
)

// serviceStartProbeWindow returns how long Start waits for an early-exit
// crash before considering the child process stably launched. On macOS, first
// execution of a newly written binary or script can spend 0.5-1s in kernel
// provenance/EndpointSecurity checks before execve completes.
func serviceStartProbeWindow() time.Duration {
	if runtime.GOOS == "darwin" {
		return 2 * time.Second
	}
	return 300 * time.Millisecond
}

var processProcRoot = "/proc"

type ServiceStatus struct {
	Name        string  `json:"name"`
	DisplayName string  `json:"display_name"`
	Installed   bool    `json:"installed"`
	Running     bool    `json:"running"`
	PID         int     `json:"pid,omitempty"`
	Status      string  `json:"status"`
	Version     string  `json:"version,omitempty"`
	Uptime      int64   `json:"uptime,omitempty"`
	Memory      int64   `json:"memory,omitempty"`
	CPU         float64 `json:"cpu,omitempty"`
	BinaryPath  string  `json:"binary_path,omitempty"`
	ConfigPath  string  `json:"config_path,omitempty"`
	LogPath     string  `json:"log_path,omitempty"`
	Error       string  `json:"error,omitempty"`
}

func NewServiceManager(app *App) *ServiceManager {
	return &ServiceManager{
		app:            app,
		procs:          map[string]*exec.Cmd{},
		restartLoops:   map[string]bool{},
		startedAt:      map[string]time.Time{},
		lastBackoff:    map[string]time.Duration{},
		deliberateStop: map[string]bool{},
		stabilizing:    map[string]int{},
	}
}

func (sm *ServiceManager) List() []ServiceStatus {
	proxyCore := "mihomo"
	if sm != nil && sm.app != nil {
		proxyCore = sm.app.activeProxyCore()
	}
	return []ServiceStatus{sm.Status("mosdns"), sm.Status(proxyCore)}
}

func (sm *ServiceManager) Status(name string) ServiceStatus {
	spec, err := sm.spec(name)
	if err != nil {
		return ServiceStatus{Name: name, Status: "unknown", Error: err.Error()}
	}
	status := ServiceStatus{Name: sm.canonicalName(name), DisplayName: spec.DisplayName, BinaryPath: spec.Binary, ConfigPath: spec.Config, LogPath: spec.Stdout}
	if _, err := os.Stat(spec.Binary); err == nil {
		status.Installed = true
	}
	pid := readPID(spec.PIDFile)
	if pid > 0 && processAliveCross(pid) {
		status.Running = true
		status.PID = pid
		status.Status = "running"
		if metrics, ok := processResourceSnapshot(pid); ok {
			status.Uptime = metrics.Uptime
			status.Memory = metrics.Memory
			status.CPU = metrics.CPU
		}
		if status.Uptime <= 0 {
			if info, err := os.Stat(spec.PIDFile); err == nil {
				status.Uptime = int64(time.Since(info.ModTime()).Seconds())
			}
		}
		return status
	}
	status.Status = "stopped"
	return status
}

func (sm *ServiceManager) Start(ctx context.Context, name string) (ServiceStatus, error) {
	return sm.start(ctx, name, true)
}

func (sm *ServiceManager) start(ctx context.Context, name string, watchOnSwitch bool) (ServiceStatus, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.startLocked(ctx, name, watchOnSwitch)
}

func (sm *ServiceManager) startIfDesired(ctx context.Context, name string) (bool, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	name = sm.canonicalName(name)
	if sm.shuttingDown {
		return false, nil
	}
	if sm.app.setting(serviceDesiredKey(name), "") != "true" {
		return false, nil
	}
	if sm.Status(name).Running {
		return false, nil
	}
	_, err := sm.startLocked(ctx, name, true)
	return true, err
}

func (sm *ServiceManager) startLocked(ctx context.Context, name string, watchOnSwitch bool) (ServiceStatus, error) {
	name = sm.canonicalName(name)
	if sm.shuttingDown {
		return sm.Status(name), errors.New("service manager is shutting down")
	}
	spec, err := sm.spec(name)
	if err != nil {
		return sm.Status(name), err
	}
	if st := sm.Status(name); st.Running {
		sm.setDesired(name, true)
		sm.app.afterServiceStart(name)
		return st, nil
	}
	if _, err := os.Stat(spec.Binary); err != nil {
		return sm.Status(name), fmt.Errorf("%s binary not installed at %s", name, spec.Binary)
	}
	// Mihomo and Sing-Box share transparent proxy / mixed / DNS / controller ports
	// and the Linux TUN interface name ("mihomo"), so ensure the peer core is
	// stopped and any stale TUN device is cleaned up before launching.
	var peerCore string
	if name == "mihomo" && sm.Status("singbox").Running {
		peerCore = "singbox"
		_, _ = sm.stopLocked(ctx, "singbox", true)
	} else if name == "singbox" && sm.Status("mihomo").Running {
		peerCore = "mihomo"
		_, _ = sm.stopLocked(ctx, "mihomo", true)
	}
	if name == "mihomo" || name == "singbox" {
		sm.app.cleanupStaleTunInterface(ctx)
	}
	if name == "mihomo" {
		if peerCore == "singbox" {
			if cfg, initialized, ok := sm.app.latestSetupConfigForSettingsRaw(); ok {
				if sm.app.syncProxyCoreOnSwitch(ctx, "singbox", "mihomo", &cfg) {
					_, _ = sm.app.insertSetupSnapshot(cfg, initialized)
					if sm.app.mihomoConfigMode() == "custom" {
						_ = sm.app.syncMihomoProxyProvidersFromSetupConfig(cfg, "system")
					} else {
						_ = sm.app.writeGeneratedConfigs(cfg)
					}
				}
			}
		}
		if err := sm.app.prepareMihomoRuntimeConfig(); err != nil {
			return sm.Status(name), fmt.Errorf("prepare Mihomo runtime policy: %w", err)
		}
	}
	if name == "singbox" && !sm.app.singboxConfigProtected() {
		if peerCore == "mihomo" {
			sm.app.syncProxyCoreOnSwitch(ctx, "mihomo", "singbox", nil)
		} else {
			sm.app.syncSingBoxFromMihomoIfEmpty(ctx)
		}
		if err := sm.app.applyManagedSingBoxConfig(ctx, false); err != nil {
			log.Printf("warning: failed to refresh managed sing-box config before start: %v", err)
		}
	}
	if name == "mosdns" {
		dns53 := setupDNS53Preflight(ctx, collectSetupPortListeners(ctx, []int{53}), true)
		if dns53.Status == "blocked" {
			return sm.Status(name), fmt.Errorf("mosdns cannot bind 53: %s", dns53.Message)
		}
	}
	if err := os.MkdirAll(filepath.Dir(spec.Stdout), 0755); err != nil {
		return sm.Status(name), err
	}
	stdout, err := os.OpenFile(spec.Stdout, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return sm.Status(name), err
	}
	stderr, err := os.OpenFile(spec.Stderr, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		stdout.Close()
		return sm.Status(name), err
	}
	stdoutOffset := openedFileSize(stdout)
	stderrOffset := openedFileSize(stderr)
	// Managed services must outlive the HTTP request that triggered them.
	// Stop/Restart owns shutdown through PID files and process signals.
	cmd := exec.CommandContext(context.Background(), spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if runtime.GOOS != "windows" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := cmd.Start(); err != nil {
		stdout.Close()
		stderr.Close()
		return sm.Status(name), err
	}
	sm.procs[name] = cmd
	sm.startedAt[name] = time.Now()
	_ = os.WriteFile(spec.PIDFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0644)
	startedAt := sm.startedAt[name]
	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		stdout.Close()
		stderr.Close()
		close(waitDone)
		sm.mu.Lock()
		removePIDFileIfMatches(spec.PIDFile, cmd.Process.Pid)
		if sm.procs[name] != cmd {
			sm.mu.Unlock()
			return
		}
		delete(sm.procs, name)
		delete(sm.startedAt, name)
		// A death while the service is still desired (service.<name>.enabled)
		// and not part of a deliberate stop is an accident: pkill, OOM, kernel
		// panic of the child — revive it with backoff.  Stop/Restart/StopAll mark
		// deliberateStop first (StopAll keeps the desired state "true" on
		// purpose, so desired alone cannot make this call).  Backoff resets only
		// after a process survived autoRestartStableUptime — quick successive
		// deaths keep the escalated interval from the previous loop.
		deliberate := sm.deliberateStop[name]
		delete(sm.deliberateStop, name)
		stabilizing := cmd.Process.Pid > 0 && sm.stabilizing[name] == cmd.Process.Pid
		revive := !deliberate && !stabilizing && !sm.shuttingDown && sm.app.setting(serviceDesiredKey(name), "") == "true"
		if !revive || time.Since(startedAt) >= autoRestartStableUptime {
			sm.lastBackoff[name] = 0
		}
		alreadyLooping := sm.restartLoops[name]
		if revive && !alreadyLooping {
			sm.restartLoops[name] = true
		}
		sm.mu.Unlock()
		if revive && !alreadyLooping {
			go sm.autoRestartLoop(name)
		}
	}()
	timer := time.NewTimer(serviceStartProbeWindow())
	defer timer.Stop()
	exitedDuringStartup := false
	select {
	case <-waitDone:
		exitedDuringStartup = true
	case <-timer.C:
		select {
		case <-waitDone:
			exitedDuringStartup = true
		default:
		}
	}
	st := sm.Status(name)
	if !exitedDuringStartup && st.Running {
		// A successful start invalidates any lingering stop intent (e.g.
		// StopAll of an already-dead process leaves one behind) so future
		// accidental deaths still auto-revive.  Start holds sm.mu already.
		delete(sm.deliberateStop, name)
		sm.setDesired(name, true)
		sm.app.afterServiceStart(name)
		if watchOnSwitch && peerCore != "" {
			sm.stabilizing[name] = st.PID
			go sm.watchProxyCoreStartup(name, peerCore, st.PID, proxyCoreStartupWatchWindow)
		}
		return st, nil
	}
	if peerCore != "" {
		// Mark deliberateStop and clear desired state BEFORE releasing sm.mu so
		// the exit-waiter goroutine cannot kick off a competing autoRestartLoop
		// while rollbackToPeerCore restores peerCore.
		sm.deliberateStop[name] = true
		delete(sm.stabilizing, name)
		sm.setDesired(name, false)
		go sm.rollbackToPeerCore(name, peerCore)
	}
	lines := make([]string, 0, 8)
	for _, item := range []struct {
		path   string
		offset int64
	}{{spec.Stdout, stdoutOffset}, {spec.Stderr, stderrOffset}} {
		if part, err := tailFileSince(item.path, item.offset, 8); err == nil {
			lines = append(lines, part...)
		}
	}
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	if len(lines) > 0 {
		return st, fmt.Errorf("%s exited after start: %s", name, strings.Join(lines, "\n"))
	}
	return st, fmt.Errorf("%s exited after start", name)
}

// watchProxyCoreStartup monitors a newly launched proxy core (singbox/mihomo)
// over a stabilization window (default 10s, probing every 1s). It logs every
// probe result and only rolls back to peerCore after consecutive failures reach
// proxyCoreStartupMaxFailures (3), avoiding false-positive rollbacks on a
// single slow probe or transient PID-file read.
func (sm *ServiceManager) watchProxyCoreStartup(name, peerCore string, pid int, window time.Duration) {
	sm.watchProxyCoreStartupWithConfig(name, peerCore, pid, window, proxyCoreStartupProbeInterval, proxyCoreStartupMaxFailures)
}

func (sm *ServiceManager) watchProxyCoreStartupWithConfig(name, peerCore string, pid int, window, interval time.Duration, maxFailures int) {
	defer func() {
		sm.mu.Lock()
		if sm.stabilizing[name] == pid {
			delete(sm.stabilizing, name)
		}
		sm.mu.Unlock()
	}()
	if window <= 0 {
		window = proxyCoreStartupWatchWindow
	}
	if interval <= 0 {
		interval = proxyCoreStartupProbeInterval
	}
	if maxFailures <= 0 {
		maxFailures = proxyCoreStartupMaxFailures
	}
	startedAt := time.Now()
	timer := time.NewTimer(window)
	defer timer.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	probeIndex := 0
	consecutiveFailures := 0
	for {
		select {
		case <-timer.C:
			if sm.app != nil {
				sm.app.LogInfo("server/process.go", "代理核心启动看门狗观察期通过", map[string]any{
					"service": name, "peer": peerCore, "pid": pid, "probes": probeIndex, "window": window.String(),
				})
			}
			return
		case <-ticker.C:
		}
		sm.mu.Lock()
		shuttingDown := sm.shuttingDown
		deliberate := sm.deliberateStop[name]
		proc := sm.procs[name]
		sm.mu.Unlock()
		if shuttingDown || deliberate {
			return
		}
		if pid > 0 && proc != nil && proc.Process != nil && proc.Process.Pid != pid {
			if sm.app != nil {
				sm.app.LogInfo("server/process.go", "代理核心已由新实例接管，结束旧看门狗观察", map[string]any{
					"service": name, "peer": peerCore, "watched_pid": pid, "active_pid": proc.Process.Pid,
				})
			}
			return
		}

		probeIndex++
		st := sm.Status(name)
		directAlive := pid > 0 && processAliveCross(pid)
		statusMatch := st.Running && (pid <= 0 || st.PID == pid)
		healthy := statusMatch || directAlive

		fields := map[string]any{
			"service":        name,
			"peer":           peerCore,
			"probe":          probeIndex,
			"elapsed_ms":     time.Since(startedAt).Milliseconds(),
			"pid":            pid,
			"status_pid":     st.PID,
			"status_running": st.Running,
			"proc_alive":     directAlive,
			"healthy":        healthy,
			"max_failures":   maxFailures,
		}
		if healthy {
			recovered := consecutiveFailures > 0
			consecutiveFailures = 0
			fields["consecutive_failures"] = 0
			if sm.app != nil {
				msg := "代理核心启动看门狗探测正常"
				if recovered {
					msg = "代理核心启动看门狗探测恢复正常"
				}
				sm.app.LogInfo("server/process.go", msg, fields)
			}
			continue
		}

		consecutiveFailures++
		fields["consecutive_failures"] = consecutiveFailures
		log.Printf("warning: proxy core startup watchdog probe #%d failed for %s (pid=%d status_running=%v status_pid=%d proc_alive=%v consecutive_failures=%d/%d)",
			probeIndex, name, pid, st.Running, st.PID, directAlive, consecutiveFailures, maxFailures)
		if sm.app != nil {
			sm.app.LogError("server/process.go", "代理核心启动看门狗探测失败", fields)
		}
		if consecutiveFailures >= maxFailures {
			var tailLines []string
			if spec, err := sm.spec(name); err == nil {
				if lines, err := tailFile(spec.Stderr, 6); err == nil && len(lines) > 0 {
					tailLines = append(tailLines, lines...)
				}
				if len(tailLines) == 0 {
					if lines, err := tailFile(spec.Stdout, 6); err == nil && len(lines) > 0 {
						tailLines = append(tailLines, lines...)
					}
				}
			}
			if len(tailLines) > 0 {
				fields["tail"] = strings.Join(tailLines, "\n")
			}
			log.Printf("warning: %s failed %d consecutive startup watchdog probes within %s; rolling back to %s to prevent outage",
				name, consecutiveFailures, window, peerCore)
			if sm.app != nil {
				sm.app.LogError("server/process.go", "代理核心连续探测失败，触发自动回滚", fields)
			}
			sm.rollbackToPeerCore(name, peerCore)
			return
		}
	}
}

func (sm *ServiceManager) rollbackToPeerCore(failedCore, peerCore string) {
	sm.mu.Lock()
	if sm.shuttingDown {
		sm.mu.Unlock()
		return
	}
	sm.deliberateStop[failedCore] = true
	delete(sm.stabilizing, failedCore)
	sm.setDesired(failedCore, false)
	sm.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := sm.start(ctx, peerCore, false); err != nil {
		log.Printf("warning: automatic rollback to %s after %s startup failure failed: %v", peerCore, failedCore, err)
		if sm.app != nil {
			sm.app.LogError("server/process.go", "代理核心自动回滚失败", map[string]any{
				"failed_core": failedCore,
				"peer_core":   peerCore,
				"error":       err.Error(),
			})
		}
		return
	}
	sm.app.revertSetupProxyCore(peerCore)
	log.Printf("info: automatically rolled back proxy core to %s after %s startup failure", peerCore, failedCore)
	if sm.app != nil {
		sm.app.LogWarn("server/process.go", "已自动回滚代理核心", map[string]any{
			"failed_core": failedCore,
			"peer_core":   peerCore,
		})
	}
}

func (a *App) revertSetupProxyCore(core string) {
	if a == nil || a.DB == nil {
		return
	}
	normalized := normalizeProxyCore(core)
	if a.activeProxyCore() == normalized {
		return
	}
	if _, err := a.DB.Exec(`update system_setups set proxy_core=?, updated_at=? where id=(select id from system_setups order by id desc limit 1)`, normalized, time.Now()); err == nil {
		a.LogInfo("server/process.go", "已同步活跃代理核心到 system_setups", map[string]any{"proxy_core": normalized})
	}
}

func (sm *ServiceManager) Stop(ctx context.Context, name string) (ServiceStatus, error) {
	return sm.stop(ctx, name, true)
}

func (sm *ServiceManager) stop(ctx context.Context, name string, persistDesired bool) (ServiceStatus, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.stopLocked(ctx, name, persistDesired)
}

func (sm *ServiceManager) stopLocked(ctx context.Context, name string, persistDesired bool) (ServiceStatus, error) {
	name = sm.canonicalName(name)
	spec, err := sm.spec(name)
	if err != nil {
		return sm.Status(name), err
	}
	// Mark the intent before signaling so the exit waiter treats the death
	// as deliberate and never queues an auto-restart — even when the desired
	// state intentionally stays "true" (StopAll / restart flows).
	sm.deliberateStop[name] = true
	pid := readPID(spec.PIDFile)
	if pid <= 0 {
		if persistDesired {
			sm.setDesired(name, false)
		}
		return sm.Status(name), nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		_ = os.Remove(spec.PIDFile)
		if persistDesired {
			sm.setDesired(name, false)
		}
		return sm.Status(name), nil
	}
	termErr := proc.Signal(syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAliveCross(pid) {
			_ = os.Remove(spec.PIDFile)
			if persistDesired {
				sm.setDesired(name, false)
			}
			if name == "mihomo" || name == "singbox" {
				sm.app.cleanupStaleTunInterface(ctx)
			}
			return sm.Status(name), nil
		}
		select {
		case <-ctx.Done():
			return sm.Status(name), ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	killErr := proc.Signal(syscall.SIGKILL)
	killDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(killDeadline) {
		if !processAliveCross(pid) {
			_ = os.Remove(spec.PIDFile)
			if persistDesired {
				sm.setDesired(name, false)
			}
			if name == "mihomo" || name == "singbox" {
				sm.app.cleanupStaleTunInterface(ctx)
			}
			return sm.Status(name), nil
		}
		select {
		case <-ctx.Done():
			return sm.Status(name), ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if killErr != nil {
		return sm.Status(name), fmt.Errorf("failed to stop %s process %d: SIGTERM=%v SIGKILL=%w", name, pid, termErr, killErr)
	}
	return sm.Status(name), fmt.Errorf("failed to stop %s process %d after SIGKILL", name, pid)
}

func (sm *ServiceManager) Restart(ctx context.Context, name string) (ServiceStatus, error) {
	if st, err := sm.stop(ctx, name, false); err != nil {
		return st, err
	}
	return sm.Start(ctx, name)
}

func (sm *ServiceManager) StopAll(ctx context.Context) error {
	var errs []string
	for _, name := range []string{"mosdns", "mihomo", "singbox"} {
		if _, err := sm.stop(ctx, name, false); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Shutdown prevents pending crash-recovery loops and concurrent API calls from
// starting new children while the parent process exits. StopAll remains
// reusable by factory-reset flows that intentionally restart services later.
func (sm *ServiceManager) Shutdown(ctx context.Context) error {
	sm.mu.Lock()
	sm.shuttingDown = true
	sm.mu.Unlock()
	return sm.StopAll(ctx)
}

func (sm *ServiceManager) StartEnabled(ctx context.Context) []string {
	var errs []string
	proxyCore := "mihomo"
	if sm != nil && sm.app != nil {
		proxyCore = sm.app.activeProxyCore()
	}
	for _, name := range []string{"mosdns", proxyCore} {
		if sm.app.setting(serviceDesiredKey(name), "") != "true" {
			continue
		}
		if _, err := sm.Start(ctx, name); err != nil {
			msg := fmt.Sprintf("failed to restore %s service: %v", name, err)
			log.Print(msg)
			errs = append(errs, msg)
		}
	}
	return errs
}

// autoRestartLoop revives a service that died while still desired.  The
// backoff starts from whatever the previous crash loop escalated to and
// doubles on every failed revival attempt up to autoRestartMaxBackoff; it
// resets once a process survives autoRestartStableUptime.  The loop exits as
// soon as the service is no longer desired, is already running again (e.g.
// a concurrent manual start), or a start succeeds.
func (sm *ServiceManager) autoRestartLoop(name string) {
	defer func() {
		sm.mu.Lock()
		delete(sm.restartLoops, name)
		sm.mu.Unlock()
	}()
	sm.mu.Lock()
	backoff := sm.lastBackoff[name]
	if backoff < autoRestartInitialBackoff {
		backoff = autoRestartInitialBackoff
	}
	sm.mu.Unlock()
	for {
		timer := time.NewTimer(backoff)
		<-timer.C
		attempted, err := sm.startIfDesired(context.Background(), name)
		if !attempted {
			return
		}
		if err == nil {
			sm.app.LogInfo("server/process.go", "子服务意外退出后已自动重启", map[string]any{
				"service": name, "waited": backoff.String(),
			})
			return
		} else {
			sm.app.LogError("server/process.go", "子服务自动重启失败，继续退避重试", map[string]any{
				"service": name, "error": err.Error(), "next_wait": (backoff * 2).String(),
			})
		}
		backoff *= 2
		if backoff > autoRestartMaxBackoff {
			backoff = autoRestartMaxBackoff
		}
		sm.mu.Lock()
		sm.lastBackoff[name] = backoff
		sm.mu.Unlock()
	}
}

func (sm *ServiceManager) setDesired(name string, enabled bool) {
	value := "false"
	if enabled {
		value = "true"
	}
	sm.app.setSetting(serviceDesiredKey(name), value)
}

func serviceDesiredKey(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "proxy", "clash":
		name = "mihomo"
	case "singbox", "sing-box":
		name = "singbox"
	}
	return "service." + name + ".enabled"
}

func normalizeProxyCore(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "singbox", "sing-box":
		return "singbox"
	default:
		return "mihomo"
	}
}

func (a *App) activeProxyCore() string {
	if a == nil || a.DB == nil {
		return "mihomo"
	}
	cfg, ok := a.latestSetupConfig()
	if !ok {
		return "mihomo"
	}
	return normalizeProxyCore(cfg.ProxyCore)
}

func (sm *ServiceManager) canonicalName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "proxy":
		if sm != nil && sm.app != nil {
			return sm.app.activeProxyCore()
		}
		return "mihomo"
	case "clash", "mihomo":
		return "mihomo"
	case "singbox", "sing-box":
		return "singbox"
	case "mosdns":
		return "mosdns"
	default:
		return strings.ToLower(strings.TrimSpace(name))
	}
}

type serviceSpec struct {
	DisplayName string
	Binary      string
	Args        []string
	Dir         string
	Config      string
	Stdout      string
	Stderr      string
	PIDFile     string
}

func (sm *ServiceManager) spec(name string) (serviceSpec, error) {
	root := sm.app.DataDir
	switch sm.canonicalName(name) {
	case "mihomo":
		bin := sm.app.currentMihomoBinaryPath()
		cfg := mihomoRuntimeConfigPath(root)
		return serviceSpec{
			DisplayName: "Mihomo",
			Binary:      bin,
			Args:        []string{"-d", filepath.Join(root, "configs/mihomo"), "-f", cfg},
			Dir:         filepath.Join(root, "configs/mihomo"),
			Config:      cfg,
			Stdout:      filepath.Join(root, "logs/mihomo.out.log"),
			Stderr:      filepath.Join(root, "logs/mihomo.err.log"),
			PIDFile:     filepath.Join(root, "data/mihomo.pid"),
		}, nil
	case "singbox":
		bin := sm.app.currentSingBoxBinaryPath()
		cfgDir := filepath.Join(root, "configs/singbox")
		cfg := filepath.Join(cfgDir, "config.json")
		return serviceSpec{
			DisplayName: "Sing-Box",
			Binary:      bin,
			Args:        []string{"run", "-c", cfg},
			Dir:         cfgDir,
			Config:      cfg,
			Stdout:      filepath.Join(root, "logs/singbox.out.log"),
			Stderr:      filepath.Join(root, "logs/singbox.err.log"),
			PIDFile:     filepath.Join(root, "data/singbox.pid"),
		}, nil
	case "mosdns":
		bin := firstExisting(
			filepath.Join(root, "data/binaries/mosdns/mosdns"),
			filepath.Join(root, "data/binaries/mosdns/latest/mosdns"),
		)
		cfgDir := filepath.Join(root, "configs/mosdns")
		return serviceSpec{
			DisplayName: "MosDNS",
			Binary:      bin,
			Args:        []string{"start", "--dir", cfgDir},
			Dir:         cfgDir,
			Config:      filepath.Join(cfgDir, "config.yaml"),
			Stdout:      filepath.Join(root, "logs/mosdns.out.log"),
			Stderr:      filepath.Join(root, "logs/mosdns.err.log"),
			PIDFile:     filepath.Join(root, "data/mosdns.pid"),
		}, nil
	default:
		return serviceSpec{}, fmt.Errorf("unknown service %s", name)
	}
}

func (a *App) currentMihomoBinaryPath() string {
	root := filepath.Join(a.DataDir, "data", "binaries", "mihomo")
	return firstExisting(
		filepath.Join(root, "mihomo"),
		filepath.Join(root, "latest", "mihomo"),
		filepath.Join(root, "mihomo-linux-amd64"),
	)
}

func (a *App) currentSingBoxBinaryPath() string {
	root := filepath.Join(a.DataDir, "data", "binaries", "singbox")
	return firstExisting(
		filepath.Join(root, "sing-box"),
		filepath.Join(root, "singbox"),
		filepath.Join(root, "latest", "sing-box"),
	)
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return paths[0]
}

func readPID(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

func removePIDFileIfMatches(path string, pid int) {
	if readPID(path) == pid {
		_ = os.Remove(path)
	}
}

func openedFileSize(file *os.File) int64 {
	if info, err := file.Stat(); err == nil {
		return info.Size()
	}
	return 0
}

func processAliveCross(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	if proc.Signal(syscall.Signal(0)) != nil {
		return false
	}
	return runtime.GOOS != "linux" || !processZombieCross(pid)
}

func processZombieCross(pid int) bool {
	body, err := os.ReadFile(filepath.Join(processProcRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	// /proc/<pid>/stat starts with "pid (comm) state" and comm may contain
	// spaces or parentheses, so locate the final closing parenthesis.
	text := string(body)
	end := strings.LastIndex(text, ") ")
	return end >= 0 && len(text) > end+2 && text[end+2] == 'Z'
}

func tailFile(path string, maxLines int) ([]string, error) {
	return tailFileSince(path, 0, maxLines)
}

func tailFileSince(path string, offset int64, maxLines int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if offset > info.Size() {
		offset = 0
	}
	if offset < 0 {
		return nil, fmt.Errorf("negative log offset: %d", offset)
	}
	return readLogTail(f, offset, info.Size(), maxLines)
}

// readLogTail reads only the blocks needed for the requested tail. size is a
// snapshot: concurrent appends are picked up by the next read.
func readLogTail(r io.ReaderAt, offset, size int64, maxLines int) ([]string, error) {
	if maxLines <= 0 || size <= offset {
		return []string{}, nil
	}
	const blockSize = 32 * 1024
	var blocks [][]byte
	newlines := 0
	for end := size; end > offset && newlines <= maxLines; {
		start := max(offset, end-blockSize)
		block := make([]byte, end-start)
		n, err := r.ReadAt(block, start)
		if err != nil {
			// A concurrent truncation invalidates this snapshot. Do not return
			// a mixture of the old tail and the newly truncated file.
			return nil, err
		}
		block = block[:n]
		blocks = append(blocks, block)
		newlines += bytes.Count(block, []byte{'\n'})
		end = start
	}
	var data []byte
	for i := len(blocks) - 1; i >= 0; i-- {
		data = append(data, blocks[i]...)
	}
	parts := bytes.Split(data, []byte{'\n'})
	if len(parts[len(parts)-1]) == 0 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > maxLines {
		parts = parts[len(parts)-maxLines:]
	}
	lines := make([]string, len(parts))
	for i, line := range parts {
		lines[i] = string(bytes.TrimSuffix(line, []byte{'\r'}))
	}
	return lines, nil
}
