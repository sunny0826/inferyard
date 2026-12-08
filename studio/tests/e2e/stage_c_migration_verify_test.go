package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
	"inferyard/studio/internal/remotenode"
)

func assertStageCEcho(t *testing.T, conn net.Conn, payload []byte) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()
	writeErr := make(chan error, 1)
	go func() { _, err := conn.Write(payload); writeErr <- err }()
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echoed payload %q: %v", string(payload), err)
	}
	if err := <-writeErr; err != nil {
		t.Fatalf("write echo payload %q: %v", string(payload), err)
	}
	if !bytes.Equal(buf, payload) {
		t.Fatalf("echo mismatch: got %q want %q", string(buf), string(payload))
	}
}

func readMigrationJSON(t *testing.T, stateDir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "migration.json"))
	if err != nil {
		t.Fatalf("read migration.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode migration.json: %v", err)
	}
	return doc
}

func migrationCandidateIdentity(t *testing.T, doc map[string]any) (int64, int64) {
	t.Helper()
	pidF, okP := doc["candidate_pid"].(float64)
	ticksF, okT := doc["candidate_start_ticks"].(float64)
	if !okP || !okT || pidF <= 0 || ticksF <= 0 {
		t.Fatalf("migration.json missing candidate identity: %+v", doc)
	}
	return int64(pidF), int64(ticksF)
}

func readStoredNodeDisplayName(t *testing.T, settingsPath, nodeID string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(settingsPath), "nodes.json"))
	if err != nil {
		t.Fatalf("read nodes.json: %v", err)
	}
	var store struct {
		Nodes []core.NodeRecord `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatalf("decode nodes.json: %v", err)
	}
	for _, rec := range store.Nodes {
		if rec.NodeID == nodeID {
			return rec.DisplayName
		}
	}
	t.Fatalf("node %q not found in nodes.json", nodeID)
	return ""
}

func assertStaleV1Fenced(t *testing.T, stateDir, hubAddr, nodeID string) {
	t.Helper()
	creds, err := remotenode.LoadCredentials(stateDir)
	if err != nil {
		t.Fatalf("LoadCredentials(%s): %v", stateDir, err)
	}
	conn, err := tls.Dial("tcp", hubAddr, creds.TLSConfig)
	if err != nil {
		t.Fatalf("dial stale v1 TLS: %v", err)
	}
	defer func() { _ = conn.Close() }()
	hello, _ := json.Marshal(map[string]any{
		"event": remote.EventHello,
		"data": map[string]any{
			"node_id": nodeID, "hostname": "stale-v1", "platform": runtime.GOOS + "/" + runtime.GOARCH, "cli_version": "0.0.44",
		},
	})
	if _, err := io.WriteString(conn, remote.HandshakeControlPrefix+"\n"+string(hello)+"\n"); err != nil {
		t.Fatalf("write stale v1 hello: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("stale v1 INFERYARD_CONTROL 1 reconnect was accepted instead of fenced out")
	}
}

func autostartManifestPath(autostartDir string) string {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(autostartDir, "io.inferyard.agent.plist")
	case "windows":
		return filepath.Join(autostartDir, "windows_run.json")
	default:
		return filepath.Join(autostartDir, "start-agent.sh")
	}
}

func parseAutostartCommand(t *testing.T, autostartDir string) ([]string, string) {
	t.Helper()
	raw, err := os.ReadFile(autostartManifestPath(autostartDir))
	if err != nil {
		t.Fatalf("read isolated autostart manifest: %v", err)
	}
	text := string(raw)
	switch runtime.GOOS {
	case "darwin":
		return parsePlistProgramArguments(t, raw), text
	case "windows":
		var doc struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("decode windows_run.json: %v", err)
		}
		return splitShellWords(doc.Value), text
	default:
		for _, line := range strings.Split(text, "\n") {
			if body, ok := strings.CutPrefix(line, "nohup "); ok {
				body, _, _ = strings.Cut(body, " >> ")
				return splitShellWords(body), text
			}
		}
		t.Fatalf("missing nohup command in %s:\n%s", autostartManifestPath(autostartDir), text)
		return nil, text
	}
}

func parsePlistProgramArguments(t *testing.T, raw []byte) []string {
	t.Helper()
	dec, wantArray, inArray := xml.NewDecoder(bytes.NewReader(raw)), false, false
	var argv []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("parse plist XML: %v", err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			if el.Name.Local == "key" {
				var key string
				_ = dec.DecodeElement(&key, &el)
				wantArray = key == "ProgramArguments"
			} else if el.Name.Local == "array" && wantArray {
				inArray, wantArray = true, false
			} else if el.Name.Local == "string" && inArray {
				var val string
				_ = dec.DecodeElement(&val, &el)
				argv = append(argv, val)
			} else {
				wantArray = false
			}
		case xml.EndElement:
			if el.Name.Local == "array" && inArray {
				return argv
			}
		}
	}
	t.Fatalf("ProgramArguments not found in plist:\n%s", string(raw))
	return nil
}

func splitShellWords(s string) []string {
	var out []string
	var cur strings.Builder
	inS, inD, esc := false, false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case esc:
			cur.WriteByte(ch)
			esc = false
		case !inS && ch == '\\':
			esc = true
		case !inD && ch == '\'':
			inS = !inS
		case !inS && ch == '"':
			inD = !inD
		case !inS && !inD && (ch == ' ' || ch == '\t'):
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func verifyV2AdoptedPingAndServices(t *testing.T, peer remote.NodePeer, wantServiceID string, wantPID, wantTicks int64) {
	t.Helper()
	var ping struct {
		OK              bool                        `json:"ok"`
		ProtocolVersion int                         `json:"protocol_version"`
		AdoptedServices []remote.AdoptedServiceInfo `json:"adopted_services"`
	}
	if err := peer.Call(context.Background(), remote.MethodNodePing, map[string]any{}, &ping); err != nil {
		t.Fatalf("v2 node.ping failed: %v", err)
	}
	if !ping.OK || ping.ProtocolVersion != remote.ProtocolVersionV2 {
		t.Fatalf("unexpected v2 node.ping response: %+v", ping)
	}
	matched := false
	for _, s := range ping.AdoptedServices {
		if s.ServiceID == wantServiceID && s.PID == wantPID && s.StartTicks == wantTicks {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("v2 node.ping missing %s (pid=%d ticks=%d): %+v", wantServiceID, wantPID, wantTicks, ping.AdoptedServices)
	}
	var listResp struct {
		Services []remotenode.ServiceRecord `json:"services"`
	}
	if err := peer.Call(context.Background(), remote.MethodServiceList, map[string]any{}, &listResp); err != nil {
		t.Fatalf("v2 service.list failed: %v", err)
	}
	for _, s := range listResp.Services {
		if s.ServiceID == wantServiceID && s.Status == "running" && s.PID == wantPID && s.StartTicks == wantTicks {
			return
		}
	}
	t.Fatalf("v2 service.list missing live %s (pid=%d ticks=%d): %+v", wantServiceID, wantPID, wantTicks, listResp.Services)
}
