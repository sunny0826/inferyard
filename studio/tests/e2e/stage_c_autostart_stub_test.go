package e2e

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type stageCAutostart struct {
	stateDir     string
	autostartDir string
	mode         string // "launch_agent", "registry_run", or "background_script"
	failSwitch   bool
	pythonPath   string

	origManifest []byte
	origMarker   []byte
	switched     bool
}

func newStageCAutostart(stateDir, autostartDir, autostartMode string, failSwitch bool, pythonPath string) *stageCAutostart {
	mode := resolveStageCAutostartMode(autostartMode)
	return &stageCAutostart{
		stateDir:     stateDir,
		autostartDir: autostartDir,
		mode:         mode,
		failSwitch:   failSwitch,
		pythonPath:   pythonPath,
	}
}

func resolveStageCAutostartMode(autostartMode string) string {
	if autostartMode == "background_script" {
		return "background_script"
	}
	switch runtime.GOOS {
	case "darwin":
		return "launch_agent"
	case "windows":
		return "registry_run"
	default:
		return "background_script"
	}
}

func (a *stageCAutostart) manifestPath() string {
	switch a.mode {
	case "launch_agent":
		return filepath.Join(a.autostartDir, "io.inferyard.agent.plist")
	case "registry_run":
		return filepath.Join(a.autostartDir, "windows_run.json")
	default:
		return filepath.Join(a.autostartDir, "start-agent.sh")
	}
}

func (a *stageCAutostart) markerPath() string {
	return filepath.Join(a.stateDir, "autostart.json")
}

func (a *stageCAutostart) installInitial() error {
	if err := os.MkdirAll(a.autostartDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(a.stateDir, 0o700); err != nil {
		return err
	}
	initialArgv := []string{"inferyard", "agent", "run", "--state-dir", a.stateDir}
	if err := a.writeManifestAndMarker(initialArgv); err != nil {
		return err
	}
	var err error
	if a.origManifest, err = os.ReadFile(a.manifestPath()); err != nil {
		return err
	}
	a.origMarker, err = os.ReadFile(a.markerPath())
	return err
}

func (a *stageCAutostart) switchTo(argv []string) (map[string]any, error) {
	if orig, err := os.ReadFile(a.manifestPath()); err == nil {
		a.origManifest = orig
	}
	if orig, err := os.ReadFile(a.markerPath()); err == nil {
		a.origMarker = orig
	}
	if err := a.writeManifestAndMarker(argv); err != nil {
		return nil, err
	}
	a.switched = true
	if a.mode == "launch_agent" {
		cmd := []string{"plutil", "-lint", a.manifestPath()}
		if err := a.recordCommand(cmd); err != nil {
			return nil, err
		}
		if out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("plutil -lint failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	}
	if a.failSwitch {
		return nil, fmt.Errorf("injected autostart switch failure")
	}
	return map[string]any{
		"mode":      a.mode,
		"installed": true,
		"path":      a.manifestPath(),
	}, nil
}

func (a *stageCAutostart) restore() error {
	if len(a.origManifest) > 0 {
		perm := os.FileMode(0o644)
		if a.mode == "background_script" {
			perm = 0o700
		}
		if err := writeAtomicBytes(a.manifestPath(), a.origManifest, perm); err != nil {
			return err
		}
	}
	if len(a.origMarker) > 0 {
		if err := writeAtomicBytes(a.markerPath(), a.origMarker, 0o600); err != nil {
			return err
		}
	}
	a.switched = false
	return nil
}

func (a *stageCAutostart) finalizeHandoff() error {
	if !a.switched {
		return nil
	}
	switch a.mode {
	case "launch_agent":
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		qDomain := posixShellQuote(domain)
		qPath := posixShellQuote(a.manifestPath())
		script := fmt.Sprintf(
			"trap '' TERM HUP; launchctl bootout %s %s >/dev/null 2>&1 || true; launchctl bootstrap %s %s",
			qDomain, qPath, qDomain, qPath,
		)
		return a.recordCommand([]string{"/bin/sh", "-c", script})
	case "background_script":
		_ = os.Remove(filepath.Join(a.stateDir, "agent.pid"))
		cmd := exec.Command(a.manifestPath())
		if a.pythonPath != "" {
			cmd.Env = withEnvOverride(os.Environ(), "PYTHONPATH", a.pythonPath)
		}
		if err := a.recordCommand([]string{a.manifestPath()}); err != nil {
			return err
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("start-agent.sh failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return nil
	}
}

func (a *stageCAutostart) writeManifestAndMarker(argv []string) error {
	var (
		manifestBytes []byte
		manifestPerm  os.FileMode = 0o644
		marker        map[string]any
		err           error
	)
	switch a.mode {
	case "launch_agent":
		manifestBytes, err = renderLaunchAgentPlist(a.stateDir, argv)
		marker = map[string]any{"mode": "launch_agent", "path": a.manifestPath(), "command": argv}
	case "registry_run":
		manifestBytes, err = json.Marshal(map[string]any{"value": formatWindowsCmdLine(argv)})
		marker = map[string]any{
			"mode": "registry_run", "value": "InferYardAgent",
			"command": []string{"reg", "add", `HKCU\Software\InferYardStageCE2EIsolated`, "/v", "InferYardAgent", "/t", "REG_SZ", "/d", formatWindowsCmdLine(argv), "/f"},
		}
	default:
		manifestBytes = []byte(renderFallbackShellScript(a.stateDir, argv))
		manifestPerm = 0o700
		marker = map[string]any{"mode": "background_script", "path": a.manifestPath(), "command": argv}
	}
	if err != nil {
		return err
	}
	if err := writeAtomicBytes(a.manifestPath(), manifestBytes, manifestPerm); err != nil {
		return err
	}
	markerBytes, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicBytes(a.markerPath(), append(markerBytes, '\n'), 0o600)
}

func (a *stageCAutostart) recordCommand(cmd []string) error {
	path := filepath.Join(a.autostartDir, "commands.json")
	var recorded [][]string
	if raw, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &recorded)
	}
	recorded = append(recorded, append([]string(nil), cmd...))
	data, err := json.Marshal(recorded)
	if err != nil {
		return err
	}
	return writeAtomicBytes(path, data, 0o600)
}

func renderLaunchAgentPlist(stateDir string, argv []string) ([]byte, error) {
	logPath := filepath.Join(stateDir, "agent.log")
	var b bytes.Buffer
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	writePlistKeyString(&b, "Label", "io.inferyard.agent")
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range argv {
		b.WriteString("\t\t<string>")
		if err := xml.EscapeText(&b, []byte(arg)); err != nil {
			return nil, err
		}
		b.WriteString("</string>\n")
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n\t<true/>\n")
	writePlistKeyString(&b, "ProcessType", "Background")
	writePlistKeyString(&b, "StandardOutPath", logPath)
	writePlistKeyString(&b, "StandardErrorPath", logPath)
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes(), nil
}

func writePlistKeyString(b *bytes.Buffer, key, value string) {
	b.WriteString("\t<key>")
	_ = xml.EscapeText(b, []byte(key))
	b.WriteString("</key>\n\t<string>")
	_ = xml.EscapeText(b, []byte(value))
	b.WriteString("</string>\n")
}

func renderFallbackShellScript(stateDir string, argv []string) string {
	logPath := posixShellQuote(filepath.Join(stateDir, "agent.log"))
	pidPath := posixShellQuote(filepath.Join(stateDir, "agent.pid"))
	quotedArgs := make([]string, len(argv))
	for i, arg := range argv {
		quotedArgs[i] = posixShellQuote(arg)
	}
	return fmt.Sprintf(
		"#!/bin/sh\nset -eu\nif [ -f %s ] && kill -0 \"$(cat %s)\" 2>/dev/null; then exit 0; fi\nnohup %s >> %s 2>&1 </dev/null &\necho $! > %s\n",
		pidPath, pidPath, strings.Join(quotedArgs, " "), logPath, pidPath,
	)
}

func posixShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func formatWindowsCmdLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = quoteWindowsArg(arg)
	}
	return strings.Join(parts, " ")
}

func quoteWindowsArg(arg string) string {
	needQuote := arg == "" || strings.ContainsAny(arg, " \t\"")
	if !needQuote {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	bs := 0
	for i := 0; i < len(arg); i++ {
		switch arg[i] {
		case '\\':
			bs++
		case '"':
			for range bs*2 + 1 {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			bs = 0
		default:
			for range bs {
				b.WriteByte('\\')
			}
			b.WriteByte(arg[i])
			bs = 0
		}
	}
	for range bs * 2 {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}

func writeAtomicBytes(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpName, perm); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	keep = true
	return nil
}
