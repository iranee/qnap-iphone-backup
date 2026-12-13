package config

import "path/filepath"

// Paths 是从已校验 Runtime 派生的全部可写路径。
type Paths struct {
	PairingDir             string
	RuntimeDir             string
	USBMuxSocket           string
	WiFiMuxSocket          string
	BackupJobsDir          string
	ConfigsRoot            string
	BackupsRoot            string
	BackupBase             string
	BackupConfigFile       string
	NotificationConfigFile string
	SecretsFile            string
	AuthCredentialsFile    string
	AuthSessionsFile       string
	AdminPasswordFile      string
	SecretKeyFile          string
	CSRFSecretFile         string
}

// NewPaths 从运行配置派生全部可写路径。
func NewPaths(cfg Runtime) Paths {
	pairingDir, runtimeDir := cfg.PairingDir, cfg.RuntimeDir
	if pairingDir == "" {
		pairingDir = filepath.Join(cfg.ConfigsRoot, "lockdown")
	}
	if runtimeDir == "" {
		runtimeDir = filepath.Join(cfg.ConfigsRoot, "run")
	}
	return Paths{
		PairingDir:             pairingDir,
		RuntimeDir:             runtimeDir,
		USBMuxSocket:           filepath.Join(runtimeDir, "usbmuxd.sock"),
		WiFiMuxSocket:          filepath.Join(runtimeDir, "netmuxd.sock"),
		BackupJobsDir:          filepath.Join(cfg.ConfigsRoot, "backup-jobs", "v1"),
		ConfigsRoot:            cfg.ConfigsRoot,
		BackupsRoot:            cfg.BackupsRoot,
		BackupBase:             cfg.BackupsRoot,
		BackupConfigFile:       filepath.Join(cfg.ConfigsRoot, "backup_configs.json"),
		NotificationConfigFile: filepath.Join(cfg.ConfigsRoot, "notification_configs.json"),
		SecretsFile:            filepath.Join(cfg.ConfigsRoot, "secrets.enc"),
		AuthCredentialsFile:    filepath.Join(cfg.ConfigsRoot, "auth_credentials.json"),
		AuthSessionsFile:       filepath.Join(cfg.ConfigsRoot, "auth_sessions.json"),
		AdminPasswordFile:      filepath.Join(cfg.ConfigsRoot, "admin_password"),
		SecretKeyFile:          filepath.Join(cfg.ConfigsRoot, "secret_key"),
		CSRFSecretFile:         filepath.Join(cfg.ConfigsRoot, "csrf_secret.json"),
	}
}
