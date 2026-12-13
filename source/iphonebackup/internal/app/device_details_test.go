package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func deviceDetailsTestPlist(body string) string {
	return `<?xml version="1.0"?><plist version="1.0"><dict>` + body + `</dict></plist>`
}

// 只有已登记的设备才读取详情；这些用例守护的是读取与解析，统一补登记前提。
func newDeviceDetailsTestApp() *application {
	app := newApplication()
	app.configs["SYNTHETIC-DETAILS"] = &backupConfig{UDID: "SYNTHETIC-DETAILS", RegistrationState: registrationRegistered}
	return app
}

const deviceDetailsTestRoot = `<key>ProductType</key><string>iPhone17,1</string>
<key>ProductVersion</key><string>18.1</string><key>BuildVersion</key><string>22B83</string>
<key>ModelNumber</key><string>TEST-MODEL</string><key>SerialNumber</key><string>SYNTHETIC-SERIAL</string>
<key>HardwareModel</key><string>TEST-BOARD</string>
<key>ActivationState</key><string>Activated</string><key>DeviceClass</key><string>iPhone</string>
<key>Language</key><string>zh-Hans</string><key>WillEncrypt</key><false/>
<key>ChipID</key><integer>0</integer><key>UniqueChipID</key><integer>18446744073709551615</integer>
<key>LastCloudBackupDate</key><date>2026-11-29T08:00:00+08:00</date>`

func deviceDetailsTestOverview() map[string]any {
	return map[string]any{
		"ProductType": "iPhone17,1", "ActivationState": "Activated", "DeviceClass": "iPhone",
		"Language": "zh-Hans", "WillEncrypt": false, "ChipID": int64(0),
		"UniqueChipID": "18446744073709551615", "LastCloudBackupDate": "2026-11-29T00:00:00Z",
	}
}

func deviceDetailsTestRunner(t *testing.T, root, disk, wireless, battery, charging string, readErr error) cmdRunner {
	t.Helper()
	return func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin == cmdIdevicePair {
			return nil, nil // 仅模拟现有配对路径，不执行设备命令。
		}
		if bin != cmdIdeviceInfo {
			t.Error("unexpected command during detail refresh")
			return nil, errors.New("unexpected command")
		}
		switch {
		case argsHasPair(args, "-k", "DeviceName"):
			return []byte("Synthetic phone"), readErr
		case argsHasPair(args, "-k", "BatteryCurrentCapacity"):
			return []byte(battery), readErr
		case argsHasPair(args, "-k", "ExternalConnected"):
			return []byte(charging), readErr
		case argsHasPair(args, "-q", "com.apple.disk_usage") && argsHas(args, "-x"):
			return []byte(disk), readErr
		case argsHasPair(args, "-q", "com.apple.mobile.wireless_lockdown") && argsHas(args, "-x"):
			return []byte(wireless), readErr
		case argsHas(args, "-x") && !argsHas(args, "-q"):
			return []byte(root), readErr
		default:
			t.Error("unexpected detail query")
			return nil, errors.New("unexpected detail query")
		}
	}
}

func deviceDetailsTestSuccessRunner(t *testing.T) cmdRunner {
	return deviceDetailsTestRunner(t, deviceDetailsTestPlist(deviceDetailsTestRoot),
		deviceDetailsTestPlist(`<key>TotalDiskCapacity</key><integer>128000000000</integer><key>AmountDataAvailable</key><integer>0</integer>`),
		deviceDetailsTestPlist(`<key>EnableWifiConnections</key><false/>`), "0", "false", nil)
}

func assertDeviceDetailsTestSuccess(t *testing.T, d *device) {
	t.Helper()
	if d.Name != "Synthetic phone" || d.DeviceType != "iPhone17,1" || d.BatteryLevel != 0 || !d.BatteryKnown || d.IsCharging || !d.ChargingKnown {
		t.Fatal("live identity/battery/charging fields were not propagated")
	}
	v := d.Details
	if v.ProductVersion != "18.1" || v.BuildVersion != "22B83" || v.ModelNumber != "TEST-MODEL" || v.SerialNumber != "SYNTHETIC-SERIAL" || v.HardwareModel != "TEST-BOARD" {
		t.Fatal("live identity details were not propagated")
	}
	if v.StorageTotal == nil || *v.StorageTotal != 128000000000 || v.StorageAvailable == nil || *v.StorageAvailable != 0 || v.WiFiEnabled == nil || *v.WiFiEnabled {
		t.Fatal("known zero capacity or false wireless setting lost")
	}
	if !reflect.DeepEqual(v.OverviewFields, deviceDetailsTestOverview()) {
		t.Fatal("live overview scalar fields were not propagated exactly")
	}
}

func TestDeviceDetailsLiveReadAndBoundedQueries(t *testing.T) {
	app := newDeviceDetailsTestApp()
	runner := deviceDetailsTestSuccessRunner(t)
	calls := 0
	app.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		calls++
		return runner(ctx, bin, args, env)
	}
	d := usbDevice("SYNTHETIC-DETAILS")
	if !app.getDeviceInfoInTask(d) {
		t.Fatal("single-field name query no longer reports success")
	}
	assertDeviceDetailsTestSuccess(t, d)
	if calls != 6 {
		t.Fatalf("expected six bounded queries, got %d", calls)
	}
}

func TestDeviceDetailsRootAvoidsRedundantDomains(t *testing.T) {
	app := newDeviceDetailsTestApp()
	root := deviceDetailsTestRoot + `<key>TotalDiskCapacity</key><integer>128</integer><key>AmountDataAvailable</key><integer>0</integer><key>EnableWifiConnections</key><false/>`
	runner := deviceDetailsTestRunner(t, deviceDetailsTestPlist(root), "", "", "100", "true", nil)
	calls := 0
	app.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		calls++
		if argsHasPair(args, "-q", "com.apple.disk_usage") || argsHasPair(args, "-q", "com.apple.mobile.wireless_lockdown") {
			t.Error("valid root values must not trigger redundant domain queries")
		}
		return runner(ctx, bin, args, env)
	}
	d := usbDevice("SYNTHETIC-DETAILS")
	app.getDeviceInfoInTask(d)
	if calls != 4 || d.Details.StorageAvailable == nil || *d.Details.StorageAvailable != 0 || d.Details.WiFiEnabled == nil || *d.Details.WiFiEnabled {
		t.Fatal("zero/false root values must count as present")
	}
}

func TestDeviceDetailsMissingFailedAndInvalidPlists(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		err          error
	}{
		{"missing", deviceDetailsTestPlist(""), nil},
		{"empty", "", nil},
		{"malformed", "<plist><dict>", nil},
		{"failure with output", deviceDetailsTestPlist(deviceDetailsTestRoot), errors.New("synthetic read failure")},
		{"binary rejected", "bplist00synthetic", nil},
		{"oversized", strings.Repeat("x", int(deviceDetailsPlistLimit)+1), nil},
		{"wrong types", deviceDetailsTestPlist(`<key>ProductVersion</key><integer>18</integer><key>TotalDiskCapacity</key><real>128.5</real><key>AmountDataAvailable</key><integer>-1</integer><key>EnableWifiConnections</key><string>false</string>`), nil},
		{"overflow capacity", deviceDetailsTestPlist(`<key>TotalDiskCapacity</key><integer>18446744073709551615</integer>`), nil},
		{"invalid integer", deviceDetailsTestPlist(`<key>TotalDiskCapacity</key><integer>invalid</integer>`), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newDeviceDetailsTestApp()
			d := usbDevice("SYNTHETIC-DETAILS")
			app.cmdRunner = deviceDetailsTestSuccessRunner(t)
			app.getDeviceInfoInTask(d)
			old := d.Details
			app.cmdRunner = deviceDetailsTestRunner(t, tc.output, tc.output, tc.output, "", "", tc.err)
			app.getDeviceInfoInTask(d)
			if !reflect.DeepEqual(d.Details, deviceDetails{}) || d.BatteryKnown || d.ChargingKnown {
				t.Fatal("failed/missing values must be unknown, not stale or known zero")
			}
			if old.StorageTotal == nil || *old.StorageTotal != 128000000000 || old.WiFiEnabled == nil || *old.WiFiEnabled {
				t.Fatal("refresh mutated an already published scalar")
			}
			if !reflect.DeepEqual(old.OverviewFields, deviceDetailsTestOverview()) {
				t.Fatal("refresh mutated an already published overview map")
			}
		})
	}
}

func TestDeviceDetailsPartialDomainsRemainIndependent(t *testing.T) {
	app := newDeviceDetailsTestApp()
	app.cmdRunner = deviceDetailsTestRunner(t, "broken root",
		deviceDetailsTestPlist(`<key>AmountDataAvailable</key><integer>42</integer>`),
		deviceDetailsTestPlist(`<key>EnableWifiConnections</key><true/>`), "50", "false", nil)
	d := usbDevice("SYNTHETIC-DETAILS")
	app.getDeviceInfoInTask(d)
	if d.Details.ProductVersion != "" || d.Details.StorageTotal != nil || d.Details.StorageAvailable == nil || *d.Details.StorageAvailable != 42 || d.Details.WiFiEnabled == nil || !*d.Details.WiFiEnabled {
		t.Fatal("one unavailable domain must not discard other live values")
	}
}

func TestDeviceDetailsCapacityTypes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input any
		known bool
	}{
		{"zero", int64(0), true}, {"positive", int64(1024), true},
		{"max int64", int64(math.MaxInt64), true}, {"unsigned", uint64(1024), true},
		{"negative", int64(-1), false}, {"overflow", uint64(math.MaxUint64), false},
		{"real", float64(1024), false}, {"text", "1024", false},
		{"boolean", false, false}, {"missing", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if (deviceDetailCapacity(tc.input) != nil) != tc.known {
				t.Fatal("capacity presence/type validation mismatch")
			}
		})
	}
}

func TestDeviceOverviewFieldsWhitelistAndTypes(t *testing.T) {
	date := time.Date(2026, time.November, 29, 8, 0, 0, 123000000, time.FixedZone("synthetic", 8*60*60))
	flag := false
	invalidContainers := []any{nil, []byte("SYNTHETIC"), []any{false}, map[string]any{"PrivateKey": "SYNTHETIC"}, &flag, float64(0)}
	for _, tc := range []struct {
		name    string
		keys    []string
		value   any
		want    any
		invalid []any
	}{
		{
			name: "string",
			keys: []string{
				"DeviceName", "ProductType", "ActivationState", "DeviceClass", "RegulatoryModelNumber",
				"ReleaseType", "Language", "Locale", "RegionInfo", "TimeZone", "DeviceColor", "DeviceEnclosureColor",
				"CarrierBundleVersion", "PhoneNumber", "InternationalMobileEquipmentIdentity", "InternationalMobileEquipmentIdentity2",
				"InternationalMobileSubscriberIdentity", "InternationalMobileSubscriberIdentity2", "InternationalMobileSubscriberIdentityOverride",
				"IntegratedCircuitCardIdentity", "IntegratedCircuitCardIdentity2", "MobileSubscriberCountryCode", "MobileSubscriberNetworkCode",
				"SIMStatus", "SIMTrayStatus", "SIMGID1", "SIMGID2", "CPUArchitecture", "HardwarePlatform", "FirmwareVersion", "ProtocolVersion",
				"PartitionType", "BasebandVersion", "BasebandStatus", "MLBSerialNumber", "BootSessionID", "WiFiAddress", "BluetoothAddress", "EthernetAddress",
			},
			value: "synthetic", want: "synthetic",
			invalid: []any{"", " \t\n", false, int64(0), uint64(0), date},
		},
		{
			name: "boolean false",
			keys: []string{
				"WillEncrypt", "RequiresEncryption", "CloudBackupEnabled", "IsAssociated", "DeveloperModeStatus", "AirplaneMode",
				"TelephonyCapability", "SIM1IsEmbedded", "SIM2IsEmbedded", "HasSiDP", "ProductionSOC", "BrickState", "UseRaptorCerts",
				"HostAttached", "TrustedHostAttached", "VoiceOverTouchEnabledByiTunes", "ZoomTouchEnabledByiTunes", "InvertDisplayEnabledByiTunes",
				"SpeakAutoCorrectionsEnabledByiTunes", "MonoAudioEnabledByiTunes", "ClosedCaptioningEnabledByiTunes", "AssistiveTouchEnabledByiTunes",
			},
			value: false, want: false,
			invalid: []any{"false", "true", "unknown", "", int64(0), int64(1), uint64(0), date},
		},
		{
			name: "integer zero", keys: []string{"ChipID", "UniqueChipID", "DieID", "BoardId", "CertID"},
			value: int64(0), want: int64(0),
			invalid: []any{"0", "9007199254740993", false, 0, date},
		},
		{
			name: "date", keys: []string{"LastCloudBackupDate"},
			value: date, want: "2026-11-29T00:00:00.123Z",
			invalid: []any{"2026-11-29T00:00:00Z", "unknown", false, int64(0), uint64(0)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, key := range tc.keys {
				t.Run(key, func(t *testing.T) {
					if got := deviceOverviewFields(map[string]any{key: tc.value}); !reflect.DeepEqual(got, map[string]any{key: tc.want}) {
						t.Fatal("whitelisted native scalar was not preserved")
					}
					for _, bad := range append(tc.invalid, invalidContainers...) {
						if got := deviceOverviewFields(map[string]any{key: bad}); got != nil {
							t.Fatalf("invalid %T value must not escape as %s", bad, key)
						}
					}
				})
			}
		})
	}
}

func TestDeviceOverviewFieldsActivationAndUnknown(t *testing.T) {
	for _, state := range []string{"Activated", "Unactivated", "unknown"} {
		if got := deviceOverviewFields(map[string]any{"ActivationState": state}); !reflect.DeepEqual(got, map[string]any{"ActivationState": state}) {
			t.Fatal("activation state must remain a string, not a derived boolean")
		}
	}
	for _, root := range []map[string]any{nil, {}, {"ActivationState": nil}, {"WillEncrypt": "unknown"}} {
		if deviceOverviewFields(root) != nil {
			t.Fatal("missing overview fields must be nil, not invented false values")
		}
	}
	if got := deviceOverviewFields(map[string]any{"WillEncrypt": true}); !reflect.DeepEqual(got, map[string]any{"WillEncrypt": true}) {
		t.Fatal("native true must remain true")
	}
}

func TestDeviceOverviewFieldsSecretsAndExcludedKeys(t *testing.T) {
	blocked := []string{
		"HostID", "SystemBUID", "PairRecord", "PairingRecord", "Pairing", "PrivateKey", "RootPrivateKey", "HostPrivateKey",
		"Certificate", "DeviceCertificate", "HostCertificate", "RootCertificate", "EscrowBag", "Token", "AccessToken", "UnknownField",
		"ChipSerialNo", "SoftwareBehavior", "BasebandSerialNumber",
		"ProductVersion", "BuildVersion", "ModelNumber", "SerialNumber", "HardwareModel",
		"TotalDiskCapacity", "AmountDataAvailable", "EnableWifiConnections",
		"latestBackupEncrypted", "batteryPercent", "charging", "systemSpace",
	}
	for _, value := range []any{"SYNTHETIC-SECRET", false, int64(0), time.Now(), []byte("SYNTHETIC-SECRET"), map[string]any{"PrivateKey": "SYNTHETIC-SECRET"}} {
		root := map[string]any{
			"ActivationState": "Activated",
			"DeviceClass":     map[string]any{"HostID": "SYNTHETIC-SECRET"},
			"WillEncrypt":     []any{false, "SYNTHETIC-SECRET"},
			"ChipID":          []byte("SYNTHETIC-SECRET"),
		}
		for _, key := range blocked {
			root[key] = value
		}
		fields := deviceOverviewFields(root)
		if !reflect.DeepEqual(fields, map[string]any{"ActivationState": "Activated"}) {
			t.Fatal("non-whitelisted key or nested/binary value leaked into overview")
		}
		wire, err := json.Marshal(deviceDetails{OverviewFields: fields})
		if err != nil || strings.Contains(string(wire), "SYNTHETIC-SECRET") {
			t.Fatal("secret leaked into serialized device details")
		}
	}
}

func TestDeviceOverviewFieldsIntegerPrecision(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		json  string
	}{
		{"signed zero", int64(0), `0`},
		{"unsigned zero", uint64(0), `0`},
		{"signed safe max", int64(9007199254740991), `9007199254740991`},
		{"unsigned safe max", uint64(9007199254740991), `9007199254740991`},
		{"signed safe min", int64(-9007199254740991), `-9007199254740991`},
		{"signed unsafe", int64(9007199254740992), `"9007199254740992"`},
		{"unsigned unsafe", uint64(9007199254740992), `"9007199254740992"`},
		{"would round", int64(9007199254740993), `"9007199254740993"`},
		{"negative unsafe", int64(-9007199254740992), `"-9007199254740992"`},
		{"signed max", int64(math.MaxInt64), `"9223372036854775807"`},
		{"signed min", int64(math.MinInt64), `"-9223372036854775808"`},
		{"unsigned max", uint64(math.MaxUint64), `"18446744073709551615"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := deviceOverviewFields(map[string]any{"UniqueChipID": tc.value})
			wire, err := json.Marshal(fields)
			if err != nil || string(wire) != `{"UniqueChipID":`+tc.json+`}` {
				t.Fatal("integer must serialize exactly and use a string outside the JS safe range")
			}
			var decoded map[string]any
			if err := json.Unmarshal(wire, &decoded); err != nil {
				t.Fatal(err)
			}
			roundTrip, err := json.Marshal(decoded)
			if err != nil || string(roundTrip) != string(wire) {
				t.Fatal("JSON number decoding lost integer precision")
			}
		})
	}
}

func TestDeviceOverviewFieldsOwnsFreshMap(t *testing.T) {
	root := map[string]any{"ActivationState": "Activated", "Language": "zh-Hans"}
	want := map[string]any{"ActivationState": "Activated", "Language": "zh-Hans"}
	first := deviceOverviewFields(root)
	second := deviceOverviewFields(root)
	if !reflect.DeepEqual(root, want) {
		t.Fatal("overview extraction must not mutate its input")
	}
	// 仅在未发布的构造结果上检测别名；生产代码发布后绝不修改 map。
	second["Language"] = "en"
	if !reflect.DeepEqual(first, want) || !reflect.DeepEqual(root, want) {
		t.Fatal("each extraction must own a fresh map independent of the input and other results")
	}
	root["ActivationState"] = "Unactivated"
	delete(root, "Language")
	third := deviceOverviewFields(root)
	if !reflect.DeepEqual(third, map[string]any{"ActivationState": "Unactivated"}) || !reflect.DeepEqual(first, want) {
		t.Fatal("changed or missing values must not retain stale fields or mutate old results")
	}
	delete(root, "ActivationState")
	if deviceOverviewFields(root) != nil || !reflect.DeepEqual(first, want) {
		t.Fatal("empty refresh must clear current fields without clearing an old map")
	}
}

func TestDeviceDetailsBatteryAndChargingKnown(t *testing.T) {
	for _, tc := range []struct {
		name, battery, charging string
		err                     error
		batteryKnown            bool
		chargingKnown           bool
		level                   int
		isCharging              bool
	}{
		{"zero", "0", "false", nil, true, true, 0, false},
		{"hundred", "100", "true", nil, true, true, 100, true},
		{"whitespace", " 50\n", " false\n", nil, true, true, 50, false},
		{"missing", "", "", nil, false, false, 77, true},
		{"negative", "-1", "false", nil, false, true, 77, false},
		{"too large", "101", "false", nil, false, true, 77, false},
		{"fraction", "0.5", "false", nil, false, true, 77, false},
		{"not numeric", "NaN", "false", nil, false, true, 77, false},
		{"overflow", "999999999999999999999", "false", nil, false, true, 77, false},
		{"boolean battery", "true", "false", nil, false, true, 77, false},
		{"numeric charging", "50", "0", nil, true, false, 50, true},
		{"invalid charging", "50", "unknown", nil, true, false, 50, true},
		{"failed with output", "0", "false", errors.New("synthetic read failure"), false, false, 77, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newDeviceDetailsTestApp()
			app.cmdRunner = deviceDetailsTestRunner(t, "", "", "", tc.battery, tc.charging, tc.err)
			d := &device{UDID: "SYNTHETIC-DETAILS", Connection: connectTypeUSB, BatteryLevel: 77, IsCharging: true, BatteryKnown: true, ChargingKnown: true}
			app.getDeviceInfoInTask(d)
			if d.BatteryKnown != tc.batteryKnown || d.ChargingKnown != tc.chargingKnown || d.BatteryLevel != tc.level || d.IsCharging != tc.isCharging {
				t.Fatal("known flags or legacy scalar compatibility mismatch")
			}
		})
	}
}

func TestDeviceDetailsPropagationAndFreshScalars(t *testing.T) {
	for _, path := range []string{"pairing", "refresh", "scheduler"} {
		t.Run(path, func(t *testing.T) {
			const udid = "SYNTHETIC-DETAILS"
			app, _ := newDeviceRemovalTestApp(t, udid)
			refresh := func() {
				switch path {
				case "pairing":
					app.pairDeviceAndUpdateInfoInTask(*cloneDevice(app.devices[udid]), app.deviceRefreshGeneration)
				case "refresh":
					app.refreshDetails()
				case "scheduler":
					if app.updateDeviceStatusForBackup(cloneDevice(app.devices[udid]), deviceStatus{UDID: udid, Connection: connectTypeUSB, IsOnline: true}) == nil {
						t.Fatal("scheduler rejected synthetic device")
					}
				}
			}
			app.cmdRunner = deviceDetailsTestSuccessRunner(t)
			refresh()
			assertDeviceDetailsTestSuccess(t, app.devices[udid])
			old := cloneDevice(app.devices[udid])
			refresh()
			current := app.devices[udid]
			if current.Details.StorageTotal == old.Details.StorageTotal || current.Details.StorageAvailable == old.Details.StorageAvailable || current.Details.WiFiEnabled == old.Details.WiFiEnabled {
				t.Fatal("each refresh must allocate new optional scalars")
			}
			app.cmdRunner = deviceDetailsTestRunner(t, "", "", "", "", "", errors.New("synthetic read failure"))
			refresh()
			if !reflect.DeepEqual(current.Details, deviceDetails{}) || current.BatteryKnown || current.ChargingKnown {
				t.Fatal("unknown fields not propagated on failure")
			}
			assertDeviceDetailsTestSuccess(t, old)
		})
	}
}

func TestDeviceDetailsSSEIncludesKnownAndNullValues(t *testing.T) {
	app := newDeviceDetailsTestApp()
	app.hub = newEventHub()
	app.cmdRunner = deviceDetailsTestSuccessRunner(t)
	d := &device{UDID: "SYNTHETIC-DETAILS", Connection: connectTypeUSB, IsOnline: true}
	app.devices[d.UDID] = d
	app.refreshDetails()
	ch := app.hub.Subscribe()
	defer app.hub.Unsubscribe(ch)
	readFrame := func(known bool) {
		t.Helper()
		select {
		case payload := <-ch:
			var wire struct {
				Devices []map[string]any `json:"devices"`
			}
			if json.Unmarshal(payload, &wire) != nil || len(wire.Devices) != 1 {
				t.Fatal("invalid SSE status frame")
			}
			got := wire.Devices[0]
			if got["battery"] != float64(0) || got["charging"] != false || got["battery_known"] != known || got["charging_known"] != known {
				t.Fatal("SSE must retain legacy fields and expose known flags")
			}
			details, ok := got["details"].(map[string]any)
			wantCount := 8
			if known {
				wantCount++
			}
			if !ok || len(details) != wantCount {
				t.Fatal("SSE details shape mismatch")
			}
			overview, exists := details["overview_fields"]
			if known {
				want := deviceDetailsTestOverview()
				want["ChipID"] = float64(0) // JSON 解码后的安全整数；大整数仍须为字符串。
				if !exists || !reflect.DeepEqual(overview, want) {
					t.Fatal("SSE overview fields missing, imprecise or unexpected")
				}
			} else if exists {
				t.Fatal("unknown overview fields must be omitted")
			}
			for _, key := range []string{"product_version", "build_version", "model_number", "serial_number", "hardware_model"} {
				value, ok := details[key].(string)
				if !ok || (value != "") != known {
					t.Fatal("SSE identity field missing or stale")
				}
			}
			for _, key := range []string{"storage_total", "storage_available", "wifi_enabled"} {
				value, exists := details[key]
				if !exists || (value != nil) != known {
					t.Fatal("unknown optional values must be explicit JSON null")
				}
			}
			if known && (details["storage_total"] != float64(128000000000) || details["storage_available"] != float64(0) || details["wifi_enabled"] != false) {
				t.Fatal("known zero/false details lost in SSE")
			}
		default:
			t.Fatal("details change did not produce an SSE frame")
		}
	}
	app.broadcastStatus()
	readFrame(true)
	old := app.buildStatusSnapshot()
	app.refreshDetails()
	app.broadcastStatus()
	select {
	case <-ch:
		t.Fatal("equal overview values in a fresh map must not trigger duplicate SSE frames")
	default:
	}
	app.cmdRunner = deviceDetailsTestRunner(t, "", "", "", "", "", errors.New("synthetic read failure"))
	app.refreshDetails()
	app.broadcastStatus()
	readFrame(false)
	if old.Devices[0].Details.StorageAvailable == nil || *old.Devices[0].Details.StorageAvailable != 0 || !reflect.DeepEqual(old.Devices[0].Details.OverviewFields, deviceDetailsTestOverview()) {
		t.Fatal("previous SSE snapshot changed after refresh")
	}
	for _, fields := range []map[string]any{nil, {}, nil} {
		// 替换整个 map，不修改已发布实例；nil 与 empty 的 wire 表示必须相同。
		app.mu.Lock()
		app.devices[d.UDID].Details.OverviewFields = fields
		app.mu.Unlock()
		app.broadcastStatus()
		select {
		case <-ch:
			t.Fatal("unchanged or nil/empty overview details must not trigger duplicate SSE frames")
		default:
		}
	}
	// 已取消的请求仍生成首帧然后退出；不启动 HTTP 服务器或连接设备。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	app.handleEvents(w, r)
	if w.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(w.Body.String(), `"details":`) || !strings.Contains(w.Body.String(), `"storage_total":null`) || !strings.Contains(w.Body.String(), `"battery_known":false`) {
		t.Fatal("initial SSE frame does not expose unknown details")
	}
}

func TestDeviceDetailsPlistStreamingLimit(t *testing.T) {
	base := deviceDetailsTestPlist("")
	for _, extra := range []int{0, 1} {
		app := newApplication()
		output := base + strings.Repeat(" ", int(deviceDetailsPlistLimit)-len(base)+extra)
		app.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, _ string, _ []string, _ []string, stdout, stderr io.Writer) error {
			_, _ = stderr.Write([]byte("synthetic diagnostic must not enter XML"))
			_, err := io.Copy(stdout, strings.NewReader(output))
			if extra > 0 && (err == nil || ctx.Err() == nil) {
				t.Error("oversized output must fail and cancel its command")
			}
			return err
		})
		values := app.readDeviceInfoPlist(usbDevice("SYNTHETIC-DETAILS"), "")
		if (values != nil) != (extra == 0) {
			t.Fatal("1 MiB parsing/streaming boundary mismatch")
		}
	}
}

func TestDeviceDetailsCancelledAdmissionClearsKnown(t *testing.T) {
	app := newDeviceDetailsTestApp()
	app.cmdRunner = deviceDetailsTestSuccessRunner(t)
	d := usbDevice("SYNTHETIC-DETAILS")
	app.getDeviceInfoInTask(d)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.rootCtx = ctx
	app.getDeviceInfo(d)
	if d.BatteryKnown || d.ChargingKnown || !reflect.DeepEqual(d.Details, deviceDetails{}) {
		t.Fatal("cancelled refresh must not leave values marked known")
	}
}

func TestDeviceDetailsConcurrentSnapshots(t *testing.T) {
	app := newDeviceDetailsTestApp()
	app.cmdRunner = deviceDetailsTestSuccessRunner(t)
	d := &device{UDID: "SYNTHETIC-DETAILS", Connection: connectTypeUSB, IsOnline: true}
	app.devices[d.UDID] = d
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			app.refreshDetails()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			if _, err := json.Marshal(app.buildStatusSnapshot()); err != nil {
				t.Error("snapshot serialization failed")
			}
			if _, err := json.Marshal(app.devicesSnapshot()); err != nil {
				t.Error("device snapshot serialization failed")
			}
		}
	}()
	wg.Wait()
}
