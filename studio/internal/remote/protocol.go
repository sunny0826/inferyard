package remote

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const (
	peerHeartbeatInterval = 30 * time.Second
	peerReadTimeout       = 90 * time.Second
	peerWriteTimeout      = 15 * time.Second
)

type rpcResponse struct {
	result json.RawMessage
	err    *RPCError
}

func marshalRPCParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	return json.Marshal(params)
}

func decodeRPCResponse(response rpcResponse, result any) error {
	if response.err != nil {
		return response.err
	}
	if result != nil && len(response.result) > 0 {
		if err := json.Unmarshal(response.result, result); err != nil {
			return fmt.Errorf("decode RPC result: %w", err)
		}
	}
	return nil
}

func readWireLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		line = append(line, fragment...)
		if len(line) > limit {
			return nil, fmt.Errorf("protocol line exceeds %d bytes", limit)
		}
		if err == nil {
			return line, nil
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
}

func writeJSONLine(writer io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > MaxControlLineBytes {
		return fmt.Errorf("control frame exceeds maximum allowed size")
	}
	_, err = writer.Write(data)
	return err
}

func randomID(prefix string) (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(value[:]), nil
}
