package wifidevice

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func LoadClient(pairingDir string, endpoint netip.AddrPort, deviceID string) (*Client, error) {
	if !filepath.IsAbs(pairingDir) || !validIdentifier(deviceID) || strings.EqualFold(deviceID, "SystemConfiguration") {
		return nil, ErrPairing
	}
	root, err := os.OpenRoot(pairingDir)
	if err != nil {
		return nil, pairingFileError(err)
	}
	defer root.Close()
	file, err := root.OpenFile(deviceID+".plist", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, pairingFileError(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, pairingFileError(err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMessageBytes {
		return nil, ErrPairing
	}
	data, err := io.ReadAll(io.LimitReader(file, maxMessageBytes+1))
	defer clear(data)
	if err != nil {
		return nil, pairingFileError(err)
	}
	record, err := parsePairRecord(data)
	if err != nil {
		return nil, err
	}
	defer clear(record.RootPrivateKey)
	return NewClient(endpoint, deviceID, record)
}

func pairingFileError(err error) error {
	reason := errors.New("pairing record could not be read")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		reason = fs.ErrNotExist
	case errors.Is(err, fs.ErrPermission):
		reason = fs.ErrPermission
	}
	return fmt.Errorf("%w: %w", ErrPairing, reason)
}
