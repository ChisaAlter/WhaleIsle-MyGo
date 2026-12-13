//go:build !release

package main

func snapshotRaiseTraceFileForTest() func() {
	prevRaiseFile := raiseTraceFile.file
	return func() {
		if raiseTraceFile.file != nil && raiseTraceFile.file != prevRaiseFile {
			_ = raiseTraceFile.file.Close()
		}
		raiseTraceFile.file = prevRaiseFile
	}
}
