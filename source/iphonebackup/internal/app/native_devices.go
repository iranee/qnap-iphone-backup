package app

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"

	"iphonebackup/internal/wifidevice"
)

type deviceProxy interface {
	SocketAddress() string
	Close() error
}

func (app *application) usesNativeDevices() bool {
	return app.runtimeConfig.WiFiBackend == wifiBackendNative
}

func (app *application) discoveryAddress() string {
	if app.usesNativeDevices() {
		return app.paths.WiFiMuxSocket
	}
	return netmuxdAddr
}

func (app *application) usbMuxProgram() string {
	if app.usesNativeDevices() {
		return filepath.Join(app.runtimeConfig.ToolsDir, "usbmuxd-private")
	}
	return cmdUSBMuxd
}

func (app *application) prepareNativeDirectories() error {
	for _, directory := range []string{app.paths.RuntimeDir, app.paths.PairingDir} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return fmt.Errorf("create private device directory: %w", err)
		}
	}
	return nil
}

func (app *application) wifiClient(ctx context.Context, udid string) (*wifidevice.Client, error) {
	if !udidPattern.MatchString(udid) {
		return nil, wifidevice.ErrPairing
	}
	if err := app.deviceRemovalBlock(udid); err != nil {
		return nil, err
	}
	app.mu.RLock()
	err := app.connectionModeAdmissionUnsafe(&device{UDID: udid, Connection: connectTypeNetwork})
	app.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	ips, err := app.lookupNetworkIPs(ctx)
	if err != nil {
		return nil, fmt.Errorf("Wi-Fi discovery: %w", err)
	}
	ip := ips[udid]
	if ip == "" {
		app.mu.RLock()
		if cfg := app.configs[udid]; cfg != nil {
			ip = cfg.NetworkAddress
		}
		app.mu.RUnlock()
	}
	address, err := netip.ParseAddr(ip)
	if err != nil || address.IsUnspecified() || address.IsMulticast() {
		return nil, errors.New("Wi-Fi device address unavailable")
	}
	return wifidevice.LoadClient(app.paths.PairingDir, netip.AddrPortFrom(address, 62078), udid)
}

type retainedDeviceProxy struct {
	deviceProxy
	release func()
}

func (p *retainedDeviceProxy) Close() error {
	err := p.deviceProxy.Close()
	p.release()
	return err
}

func (app *application) startDeviceProxy(ctx context.Context, udid string) (deviceProxy, error) {
	release, err := app.beginConnectionTask(&device{UDID: udid, Connection: connectTypeNetwork})
	if err != nil {
		return nil, err
	}
	client, err := app.wifiClient(ctx, udid)
	if err != nil {
		release()
		return nil, err
	}
	proxy, err := wifidevice.StartProxy(ctx, app.paths.RuntimeDir, client)
	if err != nil {
		release()
		return nil, err
	}
	return &retainedDeviceProxy{deviceProxy: proxy, release: release}, nil
}

func (app *application) prepareIdeviceCommand(ctx context.Context, kind cmdKind, device *device, extraEnv []string, bin string, extraArgs []string) (context.Context, context.CancelFunc, []string, []string, error) {
	if device != nil && device.registration != nil {
		if bin != cmdIdevicePair || len(extraArgs) != 1 || (extraArgs[0] != "pair" && extraArgs[0] != "validate") || !app.registrationCurrent(device) {
			return nil, nil, nil, nil, errDiscoveryRequired
		}
	}
	app.mu.Lock()
	if err := app.connectionModeAdmissionUnsafe(device); err != nil {
		app.mu.Unlock()
		return nil, nil, nil, nil, err
	}
	// Retain through process exit/cleanup, including callers without a task lease.
	release := app.retainConnectionReferenceUnsafe(device, false)
	app.mu.Unlock()
	linked, cancelRoot := context.WithCancel(ctx)
	stopRoot := context.AfterFunc(app.rootCtx, cancelRoot)
	cmdCtx, cancel, args, env := app.ideviceCommand(linked, kind, device, extraEnv, bin, extraArgs)
	cleanup := func() {
		if cancel != nil {
			cancel()
		}
		stopRoot()
		cancelRoot()
		release()
	}
	// Native 与 legacy 均保留 -n/-u；native 的 USB/Wi-Fi 由统一 netmuxd 路由。
	return cmdCtx, cleanup, args, env, nil
}
