package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const defaultManualMinBattery = 20

// 单独成文件而不进 backupConfig：设备配置按严格字段解码，加字段会让旧版本读不了。
type manualBatteryFile struct {
	MinBattery map[string]int `json:"min_battery"`
}

func (app *application) manualBatteryPath() string {
	return filepath.Join(app.paths.ConfigsRoot, "manual_backup.json")
}

// readManualBattery 读不到或读坏都按默认值走，不拦启动。
func (app *application) readManualBattery() map[string]int {
	levels := make(map[string]int)
	data, err := os.ReadFile(app.manualBatteryPath())
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "event=manual_battery.read_failed error=%v\n", err)
		}
		return levels
	}
	var file manualBatteryFile
	if err := json.Unmarshal(data, &file); err != nil {
		fmt.Fprintf(os.Stderr, "event=manual_battery.decode_failed error=%v\n", err)
		return levels
	}
	for udid, level := range file.MinBattery {
		if udidPattern.MatchString(udid) && level >= 0 && level <= 100 {
			levels[udid] = level
		}
	}
	return levels
}

// manualMinBatteryUnsafe 返回手动备份未接电源时的最低电量，0 表示不限制。调用方持有 app.mu。
func (app *application) manualMinBatteryUnsafe(udid string) int {
	if level, ok := app.manualMinBatteryLevels[udid]; ok {
		return level
	}
	return defaultManualMinBattery
}

func (app *application) manualMinBattery(udid string) int {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.manualMinBatteryUnsafe(udid)
}

// saveManualMinBattery 先落盘再换内存。调用方持有 configPersistMu。
func (app *application) saveManualMinBattery(udid string, level int) error {
	app.mu.RLock()
	next := make(map[string]int, len(app.manualMinBatteryLevels)+1)
	for key, value := range app.manualMinBatteryLevels {
		next[key] = value
	}
	app.mu.RUnlock()
	next[udid] = level
	data, err := json.MarshalIndent(manualBatteryFile{MinBattery: next}, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(app.manualBatteryPath(), append(data, '\n'), 0600); err != nil {
		return err
	}
	app.mu.Lock()
	app.manualMinBatteryLevels = next
	app.mu.Unlock()
	return nil
}
