//go:build !darwin && !linux && !windows

package remotenode

import "errors"

func listProcessTreeEstablishedTCP(_ []int) ([]tcpEstablishedConn, error) {
	return nil, errors.New("unsupported platform")
}
