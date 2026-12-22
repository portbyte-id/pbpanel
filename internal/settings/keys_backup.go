package settings

// Panel configuration backup keys (docs/design/backups-plan.md §4.4). The
// backup service reads them on each run, so a change applies without a restart.
const (
	KeyBackupLocalDir  = "backup.local_dir"
	KeyBackupMinFree   = "backup.min_free_percent"
	KeyBackupZstdLevel = "backup.zstd_level"

	groupBackups = "Backups"
)

func backupKeys() []key {
	return []key{
		{
			meta: Meta{
				Name:        KeyBackupLocalDir,
				Type:        TypePath,
				Default:     "/www/panel/data/backups",
				Description: "Where panel backup archives and their keyring files are written. Copy this directory off the server: a backup on the same disk does not survive losing the disk.",
				Group:       groupBackups,
			},
		},
		{
			meta: Meta{
				Name:        KeyBackupMinFree,
				Type:        TypeInt,
				Default:     "10",
				Description: "A backup is refused when it would leave less than this percentage of the disk free.",
				Group:       groupBackups,
			},
			check: rangeInt(1, 50),
		},
		{
			meta: Meta{
				Name:        KeyBackupZstdLevel,
				Type:        TypeInt,
				Default:     "3",
				Description: "Compression level of backup archives. Higher is smaller and slower.",
				Group:       groupBackups,
			},
			check: rangeInt(1, 19),
		},
	}
}
