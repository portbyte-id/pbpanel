package settings

import (
	"errors"
	"strings"
	"time"
)

// Security check keys (docs/design/security-checks-plan.md §4.5). They are read
// by each scan and each fix, so a change applies without a restart.
const (
	KeySecurityExclude      = "security.integrity.exclude"
	KeySecurityMaxFiles     = "security.integrity.max_files"
	KeySecurityMaxHashBytes = "security.integrity.max_hash_bytes"
	KeySecurityClamAV       = "security.integrity.clamav"
	KeySecuritySSHWindow    = "security.ssh.confirm_window"
)

const groupSecurity = "Security"

func securityKeys() []key {
	return []key{
		{meta: Meta{
			Name:        KeySecurityExclude,
			Type:        TypeString,
			Default:     "wp-content/cache,storage/framework/cache,node_modules,.git",
			Optional:    true,
			Description: "Folders the file integrity check skips, as paths inside each site, separated by commas.",
			Group:       groupSecurity,
		}, check: func(v string) error {
			if len(v) > 4096 || strings.ContainsAny(v, "\n\r\x00") {
				return errors.New("must be a comma separated list of at most 4096 characters")
			}
			return nil
		}},
		{meta: Meta{
			Name:        KeySecurityMaxFiles,
			Type:        TypeInt,
			Default:     "200000",
			Description: "The most files the integrity check reads in one site. A site over the limit is reported.",
			Group:       groupSecurity,
		}, check: rangeInt(1000, 2000000)},
		{meta: Meta{
			Name:        KeySecurityMaxHashBytes,
			Type:        TypeInt,
			Default:     "67108864",
			Description: "Files larger than this many bytes are compared by size and time instead of content.",
			Group:       groupSecurity,
		}, check: rangeInt(1024, 1073741824)},
		{meta: Meta{
			Name:        KeySecurityClamAV,
			Type:        TypeBool,
			Default:     "true",
			Description: "Scan new and changed code files with ClamAV when it is installed.",
			Group:       groupSecurity,
		}},
		{meta: Meta{
			Name:        KeySecuritySSHWindow,
			Type:        TypeDuration,
			Default:     "120s",
			Description: "How long an SSH change waits to be confirmed before it is undone, between 60s and 600s.",
			Group:       groupSecurity,
		}, check: func(v string) error {
			d, err := time.ParseDuration(v)
			if err != nil || d < time.Minute || d > 10*time.Minute {
				return errors.New("must be a duration between 60s and 600s")
			}
			return nil
		}},
	}
}
