package imonboard

import (
	"errors"
	"log"
	"strings"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/state"
)

// Host errors contain the platform's public code/reason. Retain that useful
// feedback while excluding the precise credential values submitted by this UI.
// Underlying transport/local errors are logged and replaced with a classified
// sentence so raw error text never reaches view state.
func publicOperationError(err error, payload map[string]any) string {
	if err == nil {
		return ""
	}
	var message string
	var rejected *pluginrpc.RPCError
	if errors.As(err, &rejected) {
		code := strings.TrimSpace(rejected.Code)
		detail := strings.TrimSpace(rejected.Message)
		switch {
		case code != "" && detail != "":
			message = code + ": " + detail
		case detail != "":
			message = detail
		case code != "":
			message = code
		}
	}
	if message == "" {
		log.Printf("[imonboard] operation: %v", err)
		message = state.FaultOf(err).SentenceText()
	}
	for _, key := range []string{"appSecret", "clientSecret", "secret", "token", "botToken", "appToken", "verifyCode"} {
		if value, ok := payload[key].(string); ok && value != "" {
			message = strings.ReplaceAll(message, value, "[redacted]")
		}
	}
	if len(message) > 4096 {
		message = message[:4096] + "…"
	}
	return message
}
