package bots

import "whaleisle/internal/desktop/pluginrpc"

// Compile-time proof the native backend is a complete seam implementation.
var _ pluginrpc.DshbotBackend = (*Backend)(nil)
