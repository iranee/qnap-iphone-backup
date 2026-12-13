package app

import (
	"bytes"
	"context"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

const deviceDetailsPlistLimit = plistReadLimit(1 << 20)

// deviceDetails 是一次实时查询的值快照，不读取备份 metadata。
// 可空标量和概览 map 每轮重新分配；发布后禁止修改，允许设备/SSE 副本安全共享。
type deviceDetails struct {
	ProductVersion   string `json:"product_version"`
	BuildVersion     string `json:"build_version"`
	ModelNumber      string `json:"model_number"`
	SerialNumber     string `json:"serial_number"`
	HardwareModel    string `json:"hardware_model"`
	StorageTotal     *int64 `json:"storage_total"`
	StorageAvailable *int64 `json:"storage_available"`
	// WiFiEnabled 表示 lockdown 的无线连接开关，不是 Wi-Fi 射频/在线状态。
	WiFiEnabled    *bool          `json:"wifi_enabled"`
	OverviewFields map[string]any `json:"overview_fields,omitempty"`
}

// readDeviceInfoPlist 每次只读一个 domain；stdout 在采集和解析时均限制为 1 MiB。
// 不记录设备输出或 stderr；-x 只接受 XML，禁止解析器回退启动 plistutil。
func (app *application) readDeviceInfoPlist(d *device, domain string) map[string]any {
	ctx, cancel := context.WithCancel(app.rootCtx)
	defer cancel()
	args := []string{"-x"}
	if domain != "" {
		args = []string{"-q", domain, "-x"}
	}
	output := &backupPlistOutput{limit: deviceDetailsPlistLimit, cancel: cancel}
	err := app.runIdeviceCmdStreamEnv(ctx, cmdKindShort, d, nil, cmdIdeviceInfo, output, io.Discard, args...)
	if err != nil || output.exceeded || bytes.HasPrefix(output.Bytes(), []byte("bplist00")) {
		return nil
	}
	values, err := deviceDetailsPlistLimit.parseBackupPlist(ctx, output.Bytes(), nil)
	if err != nil {
		return nil
	}
	return values
}

// root、磁盘、无线 domain 每轮各至多一次；root 已提供有效值时不重复查询。
func (app *application) readDeviceDetailsInTask(d *device, root map[string]any) deviceDetails {
	details := deviceDetails{
		ProductVersion:   deviceDetailString(root, "ProductVersion"),
		BuildVersion:     deviceDetailString(root, "BuildVersion"),
		ModelNumber:      deviceDetailString(root, "ModelNumber"),
		SerialNumber:     deviceDetailString(root, "SerialNumber"),
		HardwareModel:    deviceDetailString(root, "HardwareModel"),
		StorageTotal:     deviceDetailCapacity(root["TotalDiskCapacity"]),
		StorageAvailable: deviceDetailCapacity(root["AmountDataAvailable"]),
		WiFiEnabled:      deviceDetailBool(root["EnableWifiConnections"]),
		OverviewFields:   deviceOverviewFields(root),
	}
	if details.StorageTotal == nil || details.StorageAvailable == nil {
		disk := app.readDeviceInfoPlist(d, "com.apple.disk_usage")
		if details.StorageTotal == nil {
			details.StorageTotal = deviceDetailCapacity(disk["TotalDiskCapacity"])
		}
		if details.StorageAvailable == nil {
			details.StorageAvailable = deviceDetailCapacity(disk["AmountDataAvailable"])
		}
	}
	if details.WiFiEnabled == nil {
		wireless := app.readDeviceInfoPlist(d, "com.apple.mobile.wireless_lockdown")
		details.WiFiEnabled = deviceDetailBool(wireless["EnableWifiConnections"])
	}
	return details
}

func deviceOverviewFields(root map[string]any) map[string]any {
	fields := make(map[string]any)
	for _, key := range []string{
		"DeviceName", "ProductType", "ActivationState",
		"DeviceClass", "RegulatoryModelNumber", "ReleaseType", "Language", "Locale",
		"RegionInfo", "TimeZone", "DeviceColor", "DeviceEnclosureColor",
		"CarrierBundleVersion", "PhoneNumber", "InternationalMobileEquipmentIdentity",
		"InternationalMobileEquipmentIdentity2", "InternationalMobileSubscriberIdentity",
		"InternationalMobileSubscriberIdentity2", "InternationalMobileSubscriberIdentityOverride",
		"IntegratedCircuitCardIdentity", "IntegratedCircuitCardIdentity2",
		"MobileSubscriberCountryCode", "MobileSubscriberNetworkCode",
		"SIMStatus", "SIMTrayStatus", "SIMGID1", "SIMGID2",
		"CPUArchitecture", "HardwarePlatform", "FirmwareVersion", "ProtocolVersion",
		"PartitionType", "BasebandVersion", "BasebandStatus", "MLBSerialNumber", "BootSessionID",
		"WiFiAddress", "BluetoothAddress", "EthernetAddress",
	} {
		if value, ok := root[key].(string); ok && strings.TrimSpace(value) != "" {
			fields[key] = value
		}
	}
	for _, key := range []string{
		"WillEncrypt", "RequiresEncryption", "CloudBackupEnabled", "IsAssociated",
		"DeveloperModeStatus", "AirplaneMode", "TelephonyCapability", "SIM1IsEmbedded", "SIM2IsEmbedded",
		"HasSiDP", "ProductionSOC", "BrickState", "UseRaptorCerts", "HostAttached", "TrustedHostAttached",
		"VoiceOverTouchEnabledByiTunes", "ZoomTouchEnabledByiTunes", "InvertDisplayEnabledByiTunes",
		"SpeakAutoCorrectionsEnabledByiTunes", "MonoAudioEnabledByiTunes",
		"ClosedCaptioningEnabledByiTunes", "AssistiveTouchEnabledByiTunes",
	} {
		if value, ok := root[key].(bool); ok {
			fields[key] = value
		}
	}
	// XML plist parser 只产生 int64/uint64；超出 JS 安全整数范围时必须转十进制字符串。
	const maxSafeInteger = 1<<53 - 1
	for _, key := range []string{"ChipID", "UniqueChipID", "DieID", "BoardId", "CertID"} {
		switch value := root[key].(type) {
		case int64:
			if value < -maxSafeInteger || value > maxSafeInteger {
				fields[key] = strconv.FormatInt(value, 10)
			} else {
				fields[key] = value
			}
		case uint64:
			if value > maxSafeInteger {
				fields[key] = strconv.FormatUint(value, 10)
			} else {
				fields[key] = value
			}
		}
	}
	// backupPlistXML 将 <date> 解析为 time.Time；不把字符串/数字猜测为日期。
	if value, ok := root["LastCloudBackupDate"].(time.Time); ok {
		fields["LastCloudBackupDate"] = value.UTC().Format(time.RFC3339Nano)
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

func deviceDetailString(values map[string]any, key string) string {
	value, _ := values[key].(string)
	return strings.TrimSpace(value)
}

func deviceDetailCapacity(raw any) *int64 {
	var value int64
	switch number := raw.(type) {
	case int64:
		if number < 0 {
			return nil
		}
		value = number
	case uint64:
		if number > math.MaxInt64 {
			return nil
		}
		value = int64(number)
	default:
		return nil
	}
	return &value
}

func deviceDetailBool(raw any) *bool {
	value, ok := raw.(bool)
	if !ok {
		return nil
	}
	return &value
}
