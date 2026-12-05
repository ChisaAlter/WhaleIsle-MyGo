//go:build !darwin

package credentials

import "os"

func decryptSafeStorage(dir string, blob []byte) ([]byte, error) {
	return decryptSafeStorageInRoot(dir, nil, blob)
}

func decryptSafeStorageInRoot(dir string, root *os.Root, blob []byte) ([]byte, error) {
	key, err := loadLocalStateKeyInRoot(dir, root)
	if err != nil {
		return nil, err
	}
	return open(key, blob)
}
