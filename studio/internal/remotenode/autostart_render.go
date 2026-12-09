package remotenode

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func resolveAutostartCommand(stateDir string, command []string) ([]string, error) {
	if len(command) == 0 {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve inferyardd executable: %w", err)
		}
		command = []string{filepath.Clean(exe), "node", "connect", "--state-dir", stateDir}
	}
	argv := make([]string, len(command))
	for i, arg := range command {
		if arg == "" || strings.ContainsRune(arg, 0) {
			return nil, errors.New("invalid autostart command")
		}
		argv[i] = arg
	}
	return argv, nil
}

// RenderLaunchAgentPlist renders the macOS LaunchAgent XML plist.
func RenderLaunchAgentPlist(stateDir string, command []string) ([]byte, error) {
	if stateDir == "" || strings.ContainsRune(stateDir, 0) {
		return nil, errors.New("invalid state directory for launch agent")
	}
	argv, err := resolveAutostartCommand(stateDir, command)
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(stateDir, "agent.log")
	var b bytes.Buffer
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	writePlistKeyString(&b, "Label", LaunchAgentLabel)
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

func systemdQuote(value, label string) (string, error) {
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", fmt.Errorf("invalid systemd %s", label)
	}
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, `%`, `%%`)
	return `"` + escaped + `"`, nil
}

// RenderSystemdUnit renders the Linux systemd user service unit.
func RenderSystemdUnit(stateDir string, command []string) (string, error) {
	argv, err := resolveAutostartCommand(stateDir, command)
	if err != nil {
		return "", err
	}
	quotedArgs := make([]string, len(argv))
	for i, arg := range argv {
		q, err := systemdQuote(arg, "ExecStart argument")
		if err != nil {
			return "", err
		}
		quotedArgs[i] = q
	}
	workDir, err := systemdQuote(stateDir, "WorkingDirectory")
	if err != nil {
		return "", err
	}
	return "[Unit]\nDescription=InferYard Node Agent\nAfter=network-online.target\n\n" +
		"[Service]\nType=simple\nKillMode=process\n" +
		"ExecStart=" + strings.Join(quotedArgs, " ") + "\n" +
		"Restart=on-failure\nRestartSec=5\n" +
		"WorkingDirectory=" + workDir + "\n\n" +
		"[Install]\nWantedBy=default.target\n", nil
}

func isShellSafeChar(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		strings.ContainsRune("_@%+=:,./-", r)
}

func posixShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		if !isShellSafeChar(r) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

// RenderFallbackScript renders the POSIX background startup script for non-systemd Linux hosts.
func RenderFallbackScript(stateDir string, command []string) (string, error) {
	argv, err := resolveAutostartCommand(stateDir, command)
	if err != nil {
		return "", err
	}
	quotedArgs := make([]string, len(argv))
	for i, arg := range argv {
		quotedArgs[i] = posixShellQuote(arg)
	}
	logPath := posixShellQuote(filepath.Join(stateDir, "agent.log"))
	pidPath := posixShellQuote(filepath.Join(stateDir, AgentPIDFilename))
	return fmt.Sprintf(
		"#!/bin/sh\nset -eu\nif [ -f %s ] && kill -0 \"$(cat %s)\" 2>/dev/null; then exit 0; fi\nnohup %s >> %s 2>&1 </dev/null &\necho $! > %s\n",
		pidPath, pidPath, strings.Join(quotedArgs, " "), logPath, pidPath,
	), nil
}

// WindowsRunKey resolves the HKCU Run registry key path.
func WindowsRunKey(override string) string {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		return trimmed
	}
	if envKey := strings.TrimSpace(os.Getenv(WindowsRunKeyEnvVar)); envKey != "" {
		return envKey
	}
	return WindowsRunKeyDefault
}

func formatWindowsCmdLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = quoteWindowsArg(arg)
	}
	return strings.Join(parts, " ")
}

func quoteWindowsArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\"") {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	bs := 0
	for i := range len(arg) {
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

// WindowsRunCommand constructs the `reg add` command registering InferYardAgent.
func WindowsRunCommand(stateDir, registryKey string, command []string) ([]string, error) {
	argv, err := resolveAutostartCommand(stateDir, command)
	if err != nil {
		return nil, err
	}
	key := WindowsRunKey(registryKey)
	if strings.ContainsAny(key, "\r\n\x00") {
		return nil, errors.New("invalid Windows registry key")
	}
	return []string{
		"reg", "add", key,
		"/v", WindowsRunValue,
		"/t", "REG_SZ",
		"/d", formatWindowsCmdLine(argv),
		"/f",
	}, nil
}
