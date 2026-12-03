package singleinstance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"time"
)

type Message struct {
	Args       []string `json:"args"`
	WorkingDir string   `json:"workingDir"`
}

const (
	Ack              = "ok\n"
	HandshakeTimeout = 2 * time.Second
)

func SocketFileName(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "mygo-" + strconv.Itoa(os.Getuid()) + "-" + hex.EncodeToString(sum[:6]) + ".sock"
}

func HandOverConn(conn net.Conn, payload []byte, timeout time.Duration) bool {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(payload); err != nil {
		return false
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		if err := uc.CloseWrite(); err != nil {
			return false
		}
	}
	ack := make([]byte, len(Ack))
	if _, err := io.ReadFull(conn, ack); err != nil {
		return false
	}
	return string(ack) == Ack
}

func HandOver(sockPath string, msg Message, dialTimeout, handshakeTimeout time.Duration) bool {
	info, err := os.Lstat(sockPath)
	if err != nil || info.IsDir() {
		return false
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return false
	}
	conn, err := net.DialTimeout("unix", sockPath, dialTimeout)
	if err != nil {
		return false
	}
	return HandOverConn(conn, payload, handshakeTimeout)
}
