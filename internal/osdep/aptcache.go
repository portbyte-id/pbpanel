package osdep

// AptCacheDir is the folder where apt keeps the packages it downloaded.
func AptCacheDir() string { return "/var/cache/apt/archives" }

// AptBinary is the package manager binary used to empty the download cache.
func AptBinary() string { return "apt-get" }

// AptCleanArgs is the argument list that empties the download cache.
func AptCleanArgs() []string { return []string{"clean"} }
