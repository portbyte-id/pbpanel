package nginx

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/portbyte-id/server-panel/internal/docker"
	"github.com/portbyte-id/server-panel/internal/native"
)

// Names. A build is stored under VersionsDir by ID; which one serves is the
// pointer kept by package images and the CurrentLink symlink that mirrors it.
const (
	// Version is the series that serves until the operator picks another.
	Version = "1.30"
	// Repo names the family of builds in the catalogue. Builds are directories
	// now, not images, but the catalogue keys its rows by this reference.
	Repo = "panel/nginx"
	// ServiceName is the name the config editor knows nginx by.
	ServiceName = "nginx"
	// UnitName is the systemd unit that runs nginx.
	UnitName = "panel-nginx.service"
)

// BuildSource describes what every build is made of, for the Nginx page.
const BuildSource = "nginx.org source, OpenSSL " + openSSLSeries + ", ModSecurity, open-appsec"

// SuggestedVersions are the nginx series the Nginx page offers, newest first. Any
// MAJOR.MINOR nginx.org publishes works, and so does a full MAJOR.MINOR.PATCH that
// pins one release; one that does not exist fails at the download inside the build,
// before anything serving is touched.
var SuggestedVersions = []string{"1.30", "1.29", "1.28"}

var versionPattern = regexp.MustCompile(`^[1-9][0-9]?\.[0-9]{1,2}(\.[0-9]{1,2})?$`)

// seriesPattern is the MAJOR.MINOR part of a version, which the build matches
// tarball names on.
var seriesPattern = regexp.MustCompile(`^[1-9][0-9]?\.[0-9]{1,2}$`)

// CheckVersion reports whether v is a version the panel will build: a series such
// as 1.30, whose newest patch the build looks up, or a release such as 1.30.1.
func CheckVersion(v string) error {
	if !versionPattern.MatchString(v) {
		return fmt.Errorf("nginx: version %q must look like 1.30 or 1.30.1", v)
	}
	return nil
}

// Series is the MAJOR.MINOR part of a version: 1.30.1 is a release of 1.30.
func Series(v string) string {
	major, rest, ok := strings.Cut(v, ".")
	if !ok {
		return v
	}
	minor, _, _ := strings.Cut(rest, ".")
	return major + "." + minor
}

// exactRelease is v when it names one release, and "" when it names a series.
func exactRelease(v string) string {
	if seriesPattern.MatchString(v) {
		return ""
	}
	return v
}

// NormalizeVersion maps a version stored before there was one build to its
// series: the post-quantum flavor was "pqc-1.30", and every build is that flavor now.
func NormalizeVersion(v string) string { return strings.TrimPrefix(v, "pqc-") }

// openSSLSeries is the OpenSSL series nginx links statically. 3.5 is the first
// with ML-KEM and ML-DSA in the default provider, and it is a long-term release.
// With it nginx offers the hybrid X25519MLKEM768 group out of the box, so no
// ssl_ecdh_curve line is needed.
const openSSLSeries = "3.5"

// Versions of libmodsecurity (ModSecurity v3) and of its nginx connector, built
// as a dynamic module. It is only loaded by a `load_module` line, so nginx behaves
// like a plain build until the configuration asks for it.
const (
	modSecurityVersion      = "3.0.14"
	modSecurityNginxVersion = "1.0.4"
)

// The OWASP Core Rule Set shipped with every build, the rules ModSecurity runs when
// a site's firewall is on. The release tarball is pinned and checked against the
// digest GitHub publishes for the asset, so a build never takes rules nobody
// looked at.
const (
	// CRSVersion is the Core Rule Set release.
	CRSVersion = "4.30.0"
	crsSHA256  = "3d678a41fd5aade34760127fef5dd64fd7a77848913fc0f70dde0cf467c94427"
)

// The open-appsec attachment, the nginx dynamic module of the second firewall
// engine. The repository has no tags or releases, so a commit is pinned and the
// archive GitHub makes of it checked against its digest: the same commit always
// yields the same tarball.
//
// The module pairs with an agent release over a versioned IPC protocol (see
// docs/design/open-appsec-plan.md), so moving this commit has to consider the
// agent pin too.
const (
	// openAppsecAttachmentVersion is the attachment commit.
	openAppsecAttachmentVersion = "4c88f6389e301fd1958b0448f0e0ce01888a20c5"
	openAppsecAttachmentSHA256  = "a46c95de2535bd91ce7120714dfcffba0c18f369d2807d8ec99cb67e01e025eb"
)

// The Brotli and zstd modules, each pinned to a commit and checked against the
// digest GitHub makes of that commit's archive. ngx_brotli has no release tags;
// zstd-nginx-module's commit is its 0.1.1 tag. Both are built into every build and
// loaded only when a setting asks (see modules.go).
const (
	ngxBrotliCommit  = "53e0fb55f250f48fe80c0ddbf6c0f7103cdbaae1"
	ngxBrotliSHA256  = "27a4352dae4ba4922f9f013f3f0d02359aceeef2701872efa42849c3ba05457a"
	zstdModuleCommit = "6be764e2bed04f889af824eff2d4dd737ebdab5a"
	zstdModuleSHA256 = "476b9d330c5b9eb6bdc5dec6fa16cac3e2a822c3047cf6c42cfe2a57714148b9"
)

//go:embed builder.Dockerfile
var builderDockerfile string

// product is what the shared native helpers call nginx in an error.
const product = "nginx"

// Host is the part of /etc/os-release a build is matched on, shared with PHP,
// which builds the same way.
type Host = native.Host

// ErrUnsupportedHost is a host the builder cannot match yet.
var ErrUnsupportedHost = native.ErrUnsupportedHost

// buildMarkers is what a finished build's archive must hold: the program, and the
// release it compiled.
var buildMarkers = []string{"sbin/nginx", "version"}

// ReadHost parses an os-release file.
func ReadHost(file string) (Host, error) { return native.ReadHost(file, product) }

func parseHost(r io.Reader) (Host, error) { return native.ParseHost(r, product) }

// BuilderImage is the image a build compiles on: the same distro and release as
// the host, so the binary links the host's own glibc. The EL family is not built
// yet: it needs a dnf builder and SELinux labels.
func BuilderImage(h Host) (string, error) { return native.BuilderImage(h, product) }

// DockerfileFor is the build recipe for one build ID on a builder image, for a
// series (the newest patch is looked up) or one release.
func DockerfileFor(base, id, version string, p Paths) []byte {
	return []byte(strings.NewReplacer(
		"@BASE@", base,
		"@BUILD_ID@", id,
		"@NGINX_SERIES_RE@", strings.ReplaceAll(Series(version), ".", `\.`),
		"@NGINX_EXACT@", exactRelease(version),
		"@OPENSSL_SERIES@", openSSLSeries,
		"@MODSEC_VERSION@", modSecurityVersion,
		"@MODSEC_NGINX_VERSION@", modSecurityNginxVersion,
		"@CRS_VERSION@", CRSVersion,
		"@CRS_SHA256@", crsSHA256,
		"@OPENAPPSEC_ATTACHMENT_SHA@", openAppsecAttachmentVersion,
		"@OPENAPPSEC_ATTACHMENT_SHA256@", openAppsecAttachmentSHA256,
		"@NGX_BROTLI_COMMIT@", ngxBrotliCommit,
		"@NGX_BROTLI_SHA256@", ngxBrotliSHA256,
		"@ZSTD_MODULE_COMMIT@", zstdModuleCommit,
		"@ZSTD_MODULE_SHA256@", zstdModuleSHA256,
		"@PREFIX@", p.BuildDir(id),
		"@CONF_PATH@", p.ConfPath(),
		"@LOG_DIR@", p.MainLogDir(),
		"@RUN_DIR@", p.RunDir(),
		"@CACHE_DIR@", p.CacheDir(),
		"@WWW_USER@", WWWUser,
	).Replace(builderDockerfile))
}

// Builder makes the build with one ID: a finished directory under VersionsDir.
type Builder interface {
	Build(ctx context.Context, id, version string, progress docker.Progress) error
}

// BuildEngine is the part of the Docker client the builder uses.
type BuildEngine = native.BuildEngine

// DockerBuilder compiles a build in a builder image and reads the prefix out of it.
type DockerBuilder struct {
	Eng BuildEngine
	P   Paths
	// OSRelease is the file the builder image is matched on; empty means
	// /etc/os-release.
	OSRelease string
}

// Build compiles build id of version and leaves it at P.BuildDir(id). The builder
// image and container are removed whether or not it worked.
func (b DockerBuilder) Build(ctx context.Context, id, version string, progress docker.Progress) error {
	return native.DockerBuilder{Eng: b.Eng, OSRelease: b.OSRelease, Spec: BuildSpec(b.P)}.Build(ctx, id, version, progress)
}

// BuildSpec is how nginx is built under p: the recipe, the prefix it is compiled
// into, and where a finished build is kept. The package CI job takes it and points
// VersionsDir somewhere else, so what it publishes is made by the recipe the host
// would run.
func BuildSpec(p Paths) native.Spec {
	return native.Spec{
		Product:         product,
		TagPrefix:       "panel/nginx-build",
		ContainerPrefix: "panel-nginx-build-",
		BuildDir:        p.BuildDir,
		VersionsDir:     p.VersionsDir,
		Dockerfile:      func(base, id, version string) []byte { return DockerfileFor(base, id, version, p) },
		Required:        buildMarkers,
	}
}
