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

func systemdQuote(value, label string, escapeDollar bool) (string, error) {
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", fmt.Errorf("invalid systemd %s", label)
	}
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, `%`, `%%`)
	if escapeDollar {
		escaped = strings.ReplaceAll(escaped, `$`, `$$`)
	}
	return `"` + escaped + `"`, nil
}

func hasASCIIControl(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	})
}

func systemdPathValue(value, label string) (string, error) {
	if value == "" || hasASCIIControl(value) ||
		strings.TrimSpace(value) != value || !strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("invalid systemd %s", label)
	}
	return strings.ReplaceAll(value, `%`, `%%`), nil
}

// RenderSystemdUnit renders the Linux systemd user service unit.
func RenderSystemdUnit(stateDir string, command []string) (string, error) {
	argv, err := resolveAutostartCommand(stateDir, command)
	if err != nil {
		return "", err
	}
	quotedArgs := make([]string, len(argv))
	for i, arg := range argv {
		q, err := systemdQuote(arg, "ExecStart argument", i > 0)
		if err != nil {
			return "", err
		}
		quotedArgs[i] = q
	}
	workDir, err := systemdPathValue(stateDir, "WorkingDirectory")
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

const fallbackScriptTemplate = `#!/bin/sh
set -eu
PID_FILE=%s
LOG_FILE=%s
_read_ticks() {
  case "${1:-}" in ''|*[!0-9]*) return 1 ;; esac
  [ -r "/proc/$1/stat" ] || return 1
  LC_ALL=C awk '{s=(NR==1?$0:s"\n"$0)} END{i=length(s);while(i>0&&substr(s,i,1)!=")")i--;if(i<=0)exit 1;n=split(substr(s,i+1),f);if(n<20||f[1]=="Z"||f[1]=="X"||f[20]!~/^[1-9][0-9]*$/)exit 1;print f[20]}' "/proc/$1/stat" 2>/dev/null
}
if [ ! -L "$PID_FILE" ] && [ -f "$PID_FILE" ]; then
  OLD_ID=$(LC_ALL=C awk '{s=s $0} END{p="";t="";if(match(s,/"pid"[ \t\r\n]*:[ \t\r\n]*[1-9][0-9]*[ \t\r\n]*[,}]/)){v=substr(s,RSTART,RLENGTH);sub(/^.*:[ \t\r\n]*/,"",v);sub(/[ \t\r\n]*[,}]$/,"",v);p=v}if(match(s,/"start_ticks"[ \t\r\n]*:[ \t\r\n]*[1-9][0-9]*[ \t\r\n]*[,}]/)){v=substr(s,RSTART,RLENGTH);sub(/^.*:[ \t\r\n]*/,"",v);sub(/[ \t\r\n]*[,}]$/,"",v);t=v}if(p!=""&&p+0>1&&t!="")print p,t}' "$PID_FILE" 2>/dev/null || true)
  if [ -n "$OLD_ID" ]; then
    OLD_PID=${OLD_ID%%%% *}
    OLD_TICKS=${OLD_ID#* }
    LIVE_TICKS=$(_read_ticks "$OLD_PID" 2>/dev/null || true)
    if [ -n "$LIVE_TICKS" ] && [ "$LIVE_TICKS" = "$OLD_TICKS" ]; then
      exit 0
    fi
  fi
fi
nohup %s >> "$LOG_FILE" 2>&1 </dev/null &
CHILD_PID=$!
CHILD_TICKS=$(_read_ticks "$CHILD_PID" 2>/dev/null || true)
case "$CHILD_TICKS" in
  ''|0|*[!0-9]*) ;;
  *)
    if [ ! -L "$PID_FILE" ]; then
      umask 077
      TMP_PID="${PID_FILE}.tmp.$$"
      printf '{"pid":%%s,"start_ticks":%%s}\n' "$CHILD_PID" "$CHILD_TICKS" > "$TMP_PID"
      if ! mv -f "$TMP_PID" "$PID_FILE"; then rm -f "$TMP_PID"; exit 1; fi
    fi
    ;;
esac
`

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
	return fmt.Sprintf(fallbackScriptTemplate, pidPath, logPath, strings.Join(quotedArgs, " ")), nil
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
