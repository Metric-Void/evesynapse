// Package selfupdate is `evesynapse -update`: the program replacing
// itself with a newer build.
//
//	evesynapse -update [-arm64|-x86]
//	    Check the release channel for a newer build of this
//	    computer's kind, and when there is one whose signature
//	    checks out download it, verify it against the checksum the
//	    signed manifest names, swap it into place, and restart onto
//	    it. With no flag the binary's own kind is used: the
//	    -arm64 and -x86 flags pick the CPU kind on this computer's
//	    operating system, Linux, Windows or macOS.
//
//	evesynapse -update -dev [-arm64|-x86]
//	    The same, from the newest development release.
//
//	evesynapse -update <url> <sha256>  /  -update <file> [sha256]
//	    Install a build from an explicit address or file: verify it
//	    really is an EveSynapse program for this kind of computer
//	    (an ELF program on Linux, a PE on Windows, a Mach-O on
//	    macOS, and matching the checksum, which a network address
//	    must come with), swap it into place, and ask the running
//	    server to restart onto it. The running process keeps its
//	    old inode during the swap, so an update can never corrupt
//	    a copy that is serving pages right now.
//
// The restart hand-off runs through the server's pidfile (package
// pidfile): on Linux the updater signals that PID, after checking
// the process really is this program, and the service manager
// (Restart=always) brings the new build up. No systemctl call is
// attempted. Windows and macOS have no service manager the updater
// can rely on, so there the update is installed and the operator
// is told plainly to restart EveSynapse to start it.
//
// What "verify" means for the release channel: the release's
// manifest has to carry a signature made with a release key this
// build was compiled with (package releasesig), and the build has to
// match the checksum that signed manifest names. A release that is
// not signed, or is signed with any other key, is refused before
// anything in it is read. The explicit forms are the operator's own
// word for a build: they check what the operator gives them, and no
// signature.
//
// The package knows nothing about the application: Run is told the
// running version rather than looking it up.
package selfupdate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/dotenv"
	"evesynapse/internal/pidfile"
	"evesynapse/internal/releasesig"
)

// ---------------------------------------------------------------------------
// -update: download, verify, swap, restart.
// ---------------------------------------------------------------------------

const (
	// updateMaxBytes caps a download: a real build is ~25 MB,
	// so 200 MB is generous headroom that still catches a runaway
	// or hostile response.
	updateMaxBytes = 200 << 20
	// updateMinBytes rejects truncated or error-page downloads:
	// no EveSynapse build has ever been under a megabyte.
	updateMinBytes = 1 << 20
	// updateDownloadTimeout bounds the whole transfer.
	updateDownloadTimeout = 5 * time.Minute
	// updateRestartWait bounds the wait for the old server to
	// stop after SIGTERM.
	updateRestartWait = 20 * time.Second
	// elfMachineAArch64 is ELF e_machine for 64-bit ARM.
	elfMachineAArch64 = 183
)

// providerCheckTimeout bounds the consultation of a single
// provider. A provider that hangs does not exhaust the whole
// update check; the walk moves on to the next provider.
var providerCheckTimeout = 10 * time.Second

// ---------------------------------------------------------------------------
// The release channel: CI publishes every build as a release
// whose assets are the package files, a tiny manifest per
// platform kind (the version it names and the checksum of the
// binary beside it) and that manifest's signature. Where the updater
// reads them from is a provider. Which providers an install
// reads, and in what order, is the install's own
// configuration: EVESYNAPSE_UPDATE_PROVIDER names one or
// more, and those are consulted in the order listed, the
// listed order is the only preference there is, so a fork
// points the updater at its own sources by listing them. The
// newest genuine (signature-checked) release among the
// consulted providers wins; when two report the same newest
// version, the earlier-listed provider is the source, and the
// manifest, its signature and the binary all come from that
// one provider's release. An install that names none walks
// an out-of-box fallback list, the three forges below, then
// the mirror:
//
//	github: the repository's releases on GitHub, the stable
//	    channel from its "latest" download address, the dev
//	    channel from its API.
//	gitlab: the project's releases on a GitLab, listed through
//	    its API.
//	forgejo: the project's releases on its own Forgejo
//	    (natems.dev), read through its API.
//	mirror: a static mirror of the releases (the project's is
//	    served from synap6.io), laid out as the channel pointer
//	    manifests beside the binaries they describe. In the
//	    fallback list it is asked last, after the three forges.
//
// Whichever provider serves them, the updater reads its kind's
// manifest, checks the signature, compares versions, and
// downloads only when the release is newer.
// ---------------------------------------------------------------------------

const (
	// elfMachineAMD64 is ELF e_machine for x86-64.
	elfMachineAMD64 = 62
	// peMachineAMD64 is the PE COFF machine for x86-64.
	peMachineAMD64 = 0x8664
	// peMachineARM64 is the PE COFF machine for 64-bit ARM.
	peMachineARM64 = 0xaa64
	// machOCPUAMD64 is the Mach-O cputype for x86-64.
	machOCPUAMD64 = 0x01000007
	// machOCPUARM64 is the Mach-O cputype for 64-bit ARM.
	machOCPUARM64 = 0x0100000c
)

// releaseAPIBaseURL is the GitLab API root the updater lists
// releases from. A var so tests can point it at a local server.
var releaseAPIBaseURL = "https://gitlab.com/api/v4"

// defaultUpdateProject is the mainline project's path on
// GitLab: the namespace and project the releases live under.
const defaultUpdateProject = "natemsz/evesynapse"

// updateProject resolves which GitLab project's releases the
// updater reads. EVESYNAPSE_UPDATE_PROJECT names it (in the
// environment, or in the .env file beside the binary). An
// install made before that setting existed carries
// EVESYNAPSE_UPDATE_REPO from the GitHub years; the project
// kept its path in the move, so that value is read as the same
// project's path when the new setting is absent.
func updateProject() string {
	for _, name := range []string{"EVESYNAPSE_UPDATE_PROJECT", "EVESYNAPSE_UPDATE_REPO"} {
		if p := strings.Trim(strings.TrimSpace(os.Getenv(name)), "/"); p != "" {
			return p
		}
	}
	return defaultUpdateProject
}

// updateAPIBase resolves the GitLab API root, honouring
// EVESYNAPSE_UPDATE_API_URL for a self-hosted GitLab.
func updateAPIBase() string {
	if u := strings.TrimSpace(os.Getenv("EVESYNAPSE_UPDATE_API_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return releaseAPIBaseURL
}

// loadInstallEnv fills in configuration from the .env file
// beside the installed binary, so a hand-run `-update` sees the
// same settings the service runs with. Values already in the
// real environment win. A file that exists but cannot be read is
// an error: it may carry the update channel, and updating from
// the wrong channel is worse than not updating.
func loadInstallEnv(target string) error {
	return dotenv.LoadFiltered(filepath.Join(filepath.Dir(target), ".env"), func(key string) bool {
		return strings.HasPrefix(key, "EVESYNAPSE_UPDATE_")
	})
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateUpdateURL(u *url.URL) error {
	if u == nil {
		return errors.New("missing update URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("refusing insecure HTTP update URL %q; HTTPS is required", u.String())
	default:
		return fmt.Errorf("unsupported update URL scheme %q", u.Scheme)
	}
}

func newUpdateHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return validateUpdateURL(req.URL)
		},
	}
}

// releaseManifest is the per-arch pointer published with each
// release: the version it names and the checksum of the binary
// beside it.
type releaseManifest struct {
	Version string `json:"version"`
	Arch    string `json:"arch"`
	SHA256  string `json:"sha256"`
}

// parseArchArg normalizes an -update arch flag ("-arm64",
// "-amd64", "-x86") to the release arch name, or "" when the
// argument isn't an arch flag.
func parseArchArg(arg string) string {
	switch strings.ToLower(strings.TrimPrefix(arg, "-")) {
	case "arm64":
		return "arm64"
	case "amd64", "x86", "x86_64", "x64":
		return "amd64"
	}
	return ""
}

// ownReleasePlatform is the platform key of the binary doing
// the updating. Linux keeps its bare arch names (arm64, amd64),
// the names the releases have always carried, so installs
// already out there keep updating against the manifests they
// already read. Windows and macOS carry the operating system
// in the key (windows-amd64, darwin-arm64), because the same
// CPU kind ships a different program there. A var so tests can
// run the Windows and macOS paths on the Linux test host.
var ownReleasePlatform = func() string {
	if runtime.GOOS == "linux" {
		return runtime.GOARCH
	}
	return runtime.GOOS + "-" + runtime.GOARCH
}

// platformOS is the operating system a platform key names:
// linux for the bare arch keys, the part before the dash
// otherwise.
func platformOS(platform string) string {
	if os, _, ok := strings.Cut(platform, "-"); ok {
		return os
	}
	return "linux"
}

// platformArch is the CPU kind a platform key names: the key
// itself on Linux, the part after the operating system
// otherwise.
func platformArch(platform string) string {
	if _, arch, ok := strings.Cut(platform, "-"); ok {
		return arch
	}
	return platform
}

// platformForArch is the platform key for a CPU kind on this
// computer's operating system: what the -arm64 and -x86 flags
// select. On Linux it is the arch itself, the name the
// releases have always carried.
func platformForArch(arch string) string {
	if runtime.GOOS == "linux" {
		return arch
	}
	return runtime.GOOS + "-" + arch
}

// platformBinaryName is the release file name of the app binary
// for a platform key: evesynapse-<key>, with .exe on Windows.
func platformBinaryName(platform string) string {
	if platformOS(platform) == "windows" {
		return "evesynapse-" + platform + ".exe"
	}
	return "evesynapse-" + platform
}

// platformManifestName is the release file name of the signed
// manifest for a platform key: latest-<key>.json.
func platformManifestName(platform string) string {
	return "latest-" + platform + ".json"
}

// executableKindForPlatform maps a platform key to the program
// a build for it has to be: its container format (elf, pe or
// macho) and the machine code inside it. A key naming no
// published platform is refused.
func executableKindForPlatform(platform string) (format string, machine uint32, ok bool) {
	var elf, pe, macho uint32
	switch platformArch(platform) {
	case "arm64":
		elf, pe, macho = elfMachineAArch64, peMachineARM64, machOCPUARM64
	case "amd64":
		elf, pe, macho = elfMachineAMD64, peMachineAMD64, machOCPUAMD64
	default:
		return "", 0, false
	}
	switch platformOS(platform) {
	case "linux":
		return "elf", elf, true
	case "windows":
		return "pe", pe, true
	case "darwin":
		return "macho", macho, true
	}
	return "", 0, false
}

// compareVersions orders dotted numeric versions: -1 when a is
// the older, 0 when equal, +1 when a is the newer. A leading
// "v" is ignored and missing parts count as 0.
//
// Versions are four plain numbers, stable.major.feature.fix
// ("0.4.1.4"): the first is 0 until there is a feature-complete stable
// release. Releases up to 0.4.01.003 padded the last two with zeros;
// those still have to be ordered correctly, because an install on one
// of them compares it with the release it is offered. Each part is
// read as a number, so the padding makes no difference: "0.4.01.003"
// is 0.4.1.3, and 0.4.1.4 is the release after it.
//
// A development build's suffix ("0.4.1.4-dev") is not part of the number:
// the numbers are compared first, and when they tie the plain
// release is the newer of the two, a dev build leads up to the
// release that carries its number.
func compareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	preA, preB := versionPrerelease(a), versionPrerelease(b)
	switch {
	case preA != "" && preB == "":
		return -1
	case preA == "" && preB != "":
		return 1
	case preA != "" && preB != "":
		return comparePrerelease(preA, preB)
	}
	return 0
}

// versionIsPrerelease reports whether v names a development
// build: anything carrying a "-suffix" after its number.
func versionIsPrerelease(v string) bool {
	return versionPrerelease(v) != ""
}

func versionPrerelease(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, '-'); i >= 0 {
		return v[i+1:]
	}
	return ""
}

func comparePrerelease(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, errA := strconv.Atoi(pa[i])
		nb, errB := strconv.Atoi(pb[i])
		switch {
		case errA == nil && errB == nil:
			if na < nb {
				return -1
			}
			return 1
		case errA == nil:
			return -1
		case errB == nil:
			return 1
		default:
			return strings.Compare(pa[i], pb[i])
		}
	}
	switch {
	case len(pa) < len(pb):
		return -1
	case len(pa) > len(pb):
		return 1
	default:
		return 0
	}
}

func versionParts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v = v[:i] // the suffix is weighed by compareVersions, not here
	}
	fields := strings.Split(v, ".")
	parts := make([]int, len(fields))
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			n = 0
		}
		parts[i] = n
	}
	return parts
}

// gitlabRelease is one release in the GitLab API's payload,
// cut to the fields the updater reads: the tag it was published
// under, whether it is still upcoming (announced for a future
// date, so not out yet), and its asset links.
type gitlabRelease struct {
	TagName  string `json:"tag_name"`
	Upcoming bool   `json:"upcoming_release"`
	Assets   struct {
		Links []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"links"`
	} `json:"assets"`
}

// listReleases fetches the update project's releases from the
// GitLab API, following its pagination. The walk is capped:
// the channels only ever want the newest releases, and the cap
// keeps a misbehaving server from walking the updater forever.
func listReleases(ctx context.Context) ([]gitlabRelease, error) {
	project := url.PathEscape(updateProject())
	client := newUpdateHTTPClient(30 * time.Second)
	var all []gitlabRelease
	for page := 1; page <= 10; page++ {
		apiURL := fmt.Sprintf("%s/projects/%s/releases?per_page=100&page=%d", updateAPIBase(), project, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "EveSynapse-Updater")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("the update server answered %s", resp.Status)
		}
		var releases []gitlabRelease
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases)
		next := resp.Header.Get("X-Next-Page")
		resp.Body.Close()
		if decodeErr != nil {
			return nil, errors.New("the update information couldn't be read")
		}
		all = append(all, releases...)
		if next == "" {
			break
		}
	}
	return all, nil
}

// selectRelease picks the release a channel installs from.
// GitLab orders its list by release date and knows nothing of
// EveSynapse's channels, so the choice is made here, by
// version: the stable channel takes the greatest version whose
// tag carries no suffix, the dev channel the greatest whose
// tag ends in -dev, as it always has. A release still upcoming
// is not out yet, whichever channel asks.
func selectRelease(releases []gitlabRelease, dev bool) (gitlabRelease, bool) {
	var best gitlabRelease
	found := false
	for _, rel := range releases {
		if rel.Upcoming || rel.TagName == "" {
			continue
		}
		if dev {
			if !strings.HasSuffix(rel.TagName, "-dev") {
				continue
			}
		} else if versionIsPrerelease(rel.TagName) {
			continue
		}
		if !found || compareVersions(rel.TagName, best.TagName) > 0 {
			best, found = rel, true
		}
	}
	return best, found
}

// updateProviders resolves which providers the updater reads
// releases from: EVESYNAPSE_UPDATE_PROVIDER, in the
// environment or the install's .env file, holds one name or a
// comma-separated list of them, walked in the order named,
// that order is the install's configuration, and the only
// preference the updater has. An install that names none
// reads the fallback list (see fetchReleaseManifest).
func updateProviders() []string {
	var providers []string
	for name := range strings.SplitSeq(os.Getenv("EVESYNAPSE_UPDATE_PROVIDER"), ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			providers = append(providers, name)
		}
	}
	return providers
}

// providerAssets resolves the channel's asset URLs against one
// named provider. The manifest walk (fetchReleaseManifest)
// resolves them per provider, so a release's manifest,
// signature and binary always come from the one release that
// won the comparison, from the provider that reported it.
func providerAssets(ctx context.Context, provider string, arch string, dev bool) (manifestURL, sigURL, binaryURL string, err error) {
	switch provider {
	case "forgejo":
		return forgejoReleaseAssets(ctx, arch, dev)
	case "gitlab":
		return gitlabReleaseAssets(ctx, arch, dev)
	case "github":
		return githubReleaseAssets(ctx, arch, dev)
	case "mirror":
		return mirrorReleaseAssets(ctx, arch, dev)
	}
	return "", "", "", fmt.Errorf("unknown update provider %q (EVESYNAPSE_UPDATE_PROVIDER names forgejo, gitlab, github or mirror)", provider)
}

// gitlabReleaseAssets resolves the channel against the GitLab
// project's release list.
func gitlabReleaseAssets(ctx context.Context, arch string, dev bool) (manifestURL, sigURL, binaryURL string, err error) {
	releases, err := listReleases(ctx)
	if err != nil {
		return "", "", "", err
	}
	rel, found := selectRelease(releases, dev)
	if !found {
		if dev {
			return "", "", "", errors.New("no dev releases found")
		}
		return "", "", "", errors.New("no releases found")
	}
	wantManifest := platformManifestName(arch)
	wantSig := wantManifest + releasesig.SigSuffix
	wantBinary := platformBinaryName(arch)
	var bundleURL string
	for _, a := range rel.Assets.Links {
		switch a.Name {
		case wantManifest:
			manifestURL = a.URL
		case wantSig:
			sigURL = a.URL
		case wantBinary:
			binaryURL = a.URL
		case releasesig.BundleName:
			bundleURL = a.URL
		}
	}
	if bundleURL != "" && binaryURL != "" {
		return bundleURL, "", binaryURL, nil
	}
	if manifestURL == "" {
		return "", "", "", fmt.Errorf("release %s has no %s asset", rel.TagName, wantManifest)
	}
	if binaryURL == "" {
		return "", "", "", fmt.Errorf("release %s has no %s asset", rel.TagName, wantBinary)
	}
	if sigURL == "" {
		if dev {
			return "", "", "", &refusal{fmt.Sprintf("the newest development release (%s) isn't signed, so there is no way to tell it from a forgery.", rel.TagName)}
		}
		return "", "", "", &refusal{"the newest release isn't signed, so there is no way to tell it from a forgery."}
	}
	return manifestURL, sigURL, binaryURL, nil
}

// releaseGitHubBaseURL is where GitHub release downloads
// live. A var so tests can point it at a local server.
var releaseGitHubBaseURL = "https://github.com"

// releaseGitHubAPIBaseURL is the GitHub API root the dev
// channel lists releases from. A var for the same reason.
var releaseGitHubAPIBaseURL = "https://api.github.com"

// updateGitHubRepo resolves the repository the github provider
// reads: EVESYNAPSE_UPDATE_REPO, the setting's original
// meaning. The project's path is the same on both services.
func updateGitHubRepo() string {
	if r := strings.Trim(strings.TrimSpace(os.Getenv("EVESYNAPSE_UPDATE_REPO")), "/"); r != "" {
		return r
	}
	return defaultUpdateProject
}

// githubAPIBase resolves the GitHub API root, honouring the
// same EVESYNAPSE_UPDATE_API_URL override as the gitlab
// provider (an enterprise host names its own API root).
func githubAPIBase() string {
	if u := strings.TrimSpace(os.Getenv("EVESYNAPSE_UPDATE_API_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return releaseGitHubAPIBaseURL
}

// githubRelease is one release in the GitHub API's payload,
// cut to the fields the dev channel reads.
type githubRelease struct {
	TagName string `json:"tag_name"`
	Draft   bool   `json:"draft"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// githubReleaseAssets resolves the channel against GitHub. The
// stable channel needs no listing: the repository's "latest"
// download address always serves the newest plain release's
// files. The dev channel lists the releases and picks the
// newest -dev one, as the gitlab provider picks from its list.
func githubReleaseAssets(ctx context.Context, arch string, dev bool) (manifestURL, sigURL, binaryURL string, err error) {
	wantManifest := platformManifestName(arch)
	wantSig := wantManifest + releasesig.SigSuffix
	wantBinary := platformBinaryName(arch)
	if !dev {
		base := releaseGitHubBaseURL + "/" + updateGitHubRepo() + "/releases/latest/download"
		if releaseFileExists(ctx, base+"/"+releasesig.BundleName) {
			return base + "/" + releasesig.BundleName, "", base + "/" + wantBinary, nil
		}
		return base + "/" + wantManifest, base + "/" + wantSig, base + "/" + wantBinary, nil
	}
	apiURL := fmt.Sprintf("%s/repos/%s/releases?per_page=100", githubAPIBase(), updateGitHubRepo())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("User-Agent", "EveSynapse-Updater")
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	client := newUpdateHTTPClient(30 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("the update server answered %s", resp.Status)
	}
	var releases []githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return "", "", "", errors.New("the update information couldn't be read")
	}
	var best *githubRelease
	for i := range releases {
		rel := &releases[i]
		if rel.Draft || rel.TagName == "" || !strings.HasSuffix(rel.TagName, "-dev") {
			continue
		}
		if best == nil || compareVersions(rel.TagName, best.TagName) > 0 {
			best = rel
		}
	}
	if best == nil {
		return "", "", "", errors.New("no dev releases found")
	}
	var bundleURL string
	for _, a := range best.Assets {
		switch a.Name {
		case wantManifest:
			manifestURL = a.URL
		case wantSig:
			sigURL = a.URL
		case wantBinary:
			binaryURL = a.URL
		case releasesig.BundleName:
			bundleURL = a.URL
		}
	}
	if bundleURL != "" && binaryURL != "" {
		return bundleURL, "", binaryURL, nil
	}
	if manifestURL == "" {
		return "", "", "", fmt.Errorf("release %s has no %s asset", best.TagName, wantManifest)
	}
	if binaryURL == "" {
		return "", "", "", fmt.Errorf("release %s has no %s asset", best.TagName, wantBinary)
	}
	if sigURL == "" {
		return "", "", "", &refusal{fmt.Sprintf("the newest development release (%s) isn't signed, so there is no way to tell it from a forgery.", best.TagName)}
	}
	return manifestURL, sigURL, binaryURL, nil
}

// releaseForgejoBaseURL is the project's own Forgejo, the
// main home of its repositories. A var so tests can point it
// at a local server.
var releaseForgejoBaseURL = "https://natems.dev"

// defaultForgejoProject is the project's path on that Forgejo:
// the organisation and repository the releases live under.
const defaultForgejoProject = "EveSynapse/evesynapse"

// updateForgejoRepo resolves the repository the forgejo
// provider reads: EVESYNAPSE_UPDATE_REPO when set, the
// project's Forgejo path otherwise. The path kept its shape
// across hosts, only the namespace differs from GitLab's.
func updateForgejoRepo() string {
	if r := strings.Trim(strings.TrimSpace(os.Getenv("EVESYNAPSE_UPDATE_REPO")), "/"); r != "" {
		return r
	}
	return defaultForgejoProject
}

// forgejoAPIBase resolves the Forgejo API root, honouring the
// same EVESYNAPSE_UPDATE_API_URL override as the other
// providers (a Forgejo hosted elsewhere names its own root,
// API path included).
func forgejoAPIBase() string {
	if u := strings.TrimSpace(os.Getenv("EVESYNAPSE_UPDATE_API_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return releaseForgejoBaseURL + "/api/v1"
}

// forgejoRelease is one release in the Forgejo API's payload,
// cut to the fields the updater reads.
type forgejoRelease struct {
	TagName string `json:"tag_name"`
	Draft   bool   `json:"draft"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// forgejoReleaseAssets resolves the channel against the
// project's Forgejo: it lists the releases and picks by
// version, the stable channel the greatest tag carrying no
// suffix, the dev channel the greatest -dev one, as the
// gitlab provider picks from its list. (The API's "latest"
// release is latest by date and can name a dev build, so the
// stable channel does not take it on trust.)
func forgejoReleaseAssets(ctx context.Context, arch string, dev bool) (manifestURL, sigURL, binaryURL string, err error) {
	wantManifest := platformManifestName(arch)
	wantSig := wantManifest + releasesig.SigSuffix
	wantBinary := platformBinaryName(arch)
	apiURL := fmt.Sprintf("%s/repos/%s/releases?limit=100", forgejoAPIBase(), updateForgejoRepo())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("User-Agent", "EveSynapse-Updater")
	client := newUpdateHTTPClient(30 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("the update server answered %s", resp.Status)
	}
	var releases []forgejoRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return "", "", "", errors.New("the update information couldn't be read")
	}
	var rel *forgejoRelease
	for i := range releases {
		r := &releases[i]
		if r.Draft || r.TagName == "" {
			continue
		}
		if dev {
			if !strings.HasSuffix(r.TagName, "-dev") {
				continue
			}
		} else if versionIsPrerelease(r.TagName) {
			continue
		}
		if rel == nil || compareVersions(r.TagName, rel.TagName) > 0 {
			rel = r
		}
	}
	if rel == nil {
		if dev {
			return "", "", "", errors.New("no dev releases found")
		}
		return "", "", "", errors.New("no releases found")
	}
	var bundleURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case wantManifest:
			manifestURL = a.URL
		case wantSig:
			sigURL = a.URL
		case wantBinary:
			binaryURL = a.URL
		case releasesig.BundleName:
			bundleURL = a.URL
		}
	}
	if bundleURL != "" && binaryURL != "" {
		return bundleURL, "", binaryURL, nil
	}
	if manifestURL == "" {
		return "", "", "", fmt.Errorf("release %s has no %s asset", rel.TagName, wantManifest)
	}
	if binaryURL == "" {
		return "", "", "", fmt.Errorf("release %s has no %s asset", rel.TagName, wantBinary)
	}
	if sigURL == "" {
		if dev {
			return "", "", "", &refusal{fmt.Sprintf("the newest development release (%s) isn't signed, so there is no way to tell it from a forgery.", rel.TagName)}
		}
		return "", "", "", &refusal{"the newest release isn't signed, so there is no way to tell it from a forgery."}
	}
	return manifestURL, sigURL, binaryURL, nil
}

// releaseMirrorBaseURL is the project's own release mirror. A
// var so tests can point it at a local server.
var releaseMirrorBaseURL = "https://cdn.synap6.io/evesynapse"

// updateMirrorBase resolves the mirror's root, honouring
// EVESYNAPSE_UPDATE_MIRROR_URL for a mirror served elsewhere.
func updateMirrorBase() string {
	if u := strings.TrimSpace(os.Getenv("EVESYNAPSE_UPDATE_MIRROR_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return releaseMirrorBaseURL
}

// mirrorReleaseAssets resolves the channel against the static
// mirror. The mirror keeps each channel's signed manifest at
// its root as the channel pointer, with the binary it
// describes beside it under the channel's directory; the
// manifest's signature and checksum are checked exactly as
// with any provider, so a mirror that serves stale or mixed
// files fails the checksum and installs nothing.
func mirrorReleaseAssets(ctx context.Context, arch string, dev bool) (manifestURL, sigURL, binaryURL string, err error) {
	base := updateMirrorBase()
	channel := "latest"
	if dev {
		channel = "latest-dev"
	}
	binary := base + "/" + channel + "/" + platformBinaryName(arch)
	if bundle := base + "/" + channel + ".json"; releaseFileExists(ctx, bundle) {
		return bundle, "", binary, nil
	}
	manifestURL = base + "/" + channel + "-" + arch + ".json"
	return manifestURL, manifestURL + releasesig.SigSuffix, base + "/" + channel + "/" + platformBinaryName(arch), nil
}

// trustedReleaseKeys is the set of keys a release has to be signed
// with: the ones compiled into this build. A var so tests can stand
// in a key of their own.
var trustedReleaseKeys = releasesig.Trusted

// refusal is a release the updater will not install because it
// cannot be shown to be genuine. It is reported apart from a check
// that merely failed: nothing was wrong with the connection, and
// trying again will not help.
type refusal struct{ why string }

func (r *refusal) Error() string { return r.why }

// releaseStatusError is an answer other than 200 for one of a
// release's files.
type releaseStatusError struct {
	code   int
	status string
}

func (e *releaseStatusError) Error() string { return "the update server answered " + e.status }

// fetchReleaseFile downloads one of a release's small files, a
// manifest or its signature, into memory. Anything over limit bytes
// is not one of those and is not read.
func fetchReleaseFile(ctx context.Context, fileURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "EveSynapse-Updater")
	client := newUpdateHTTPClient(30 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &releaseStatusError{code: resp.StatusCode, status: resp.Status}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("the update information couldn't be read")
	}
	return body, nil
}

// verifyReleaseSignature fetches the signature published beside a
// manifest and checks it against the release keys this build trusts.
// It returns the signer the read-out names: the name the trusted
// keys file records for the key that signed, when it records one,
// and the key's fingerprint. The error is a *refusal when the
// release is not signed, or not by one of those keys.
func verifyReleaseSignature(ctx context.Context, manifest []byte, sigURL string) (string, error) {
	keys, err := trustedReleaseKeys()
	if err != nil || len(keys) == 0 {
		return "", &refusal{"this copy of EveSynapse was built without a usable release key, so it can't tell a genuine release from a forgery. To install a build you trust yourself: evesynapse -update <download address> <sha256>"}
	}
	sig, err := fetchReleaseFile(ctx, sigURL, releasesig.MaxSigBytes)
	var status *releaseStatusError
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		return "", &refusal{"the newest release isn't signed, so there is no way to tell it from a forgery."}
	}
	if err != nil {
		return "", err
	}
	key, err := releasesig.VerifyingKey(keys, manifest, sig)
	if err != nil {
		return "", &refusal{"the newest release's signature doesn't check out: it was not signed with a release key this copy of EveSynapse trusts, or it was changed after it was signed."}
	}
	return signerReadout(key), nil
}

// openReleaseBundle checks a combined latest.json and returns the
// entry for this kind of computer, in the form a single manifest has.
func openReleaseBundle(raw []byte, arch string) (releaseManifest, string, error) {
	keys, err := trustedReleaseKeys()
	if err != nil || len(keys) == 0 {
		return releaseManifest{}, "", &refusal{"this copy of EveSynapse was built without a usable release key, so it can't tell a genuine release from a forgery."}
	}
	bundle, key, err := releasesig.OpenBundle(keys, raw)
	if err != nil {
		return releaseManifest{}, "", &refusal{"the newest release's signature doesn't check out: it was not signed with a release key this copy trusts."}
	}
	sum, ok := bundle.SHA256[arch]
	if !ok {
		return releaseManifest{}, "", fmt.Errorf("the newest release has no build for %q computers", arch)
	}
	return releaseManifest{Version: bundle.Version, Arch: arch, SHA256: sum}, signerReadout(key), nil
}

// releaseFileExists reports whether a provider serves a file. Any
// failure counts as no, so the caller uses the per-platform files.
func releaseFileExists(ctx context.Context, fileURL string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, fileURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "EveSynapse-Updater")
	client := newUpdateHTTPClient(10 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// signerName names a release key for the read-out: the label
// the trusted keys file records for it, "" when it records
// none. A var so tests can stand in a label of their own.
var signerName = func(key ed25519.PublicKey) string {
	labeled, err := releasesig.TrustedKeys()
	if err != nil {
		return ""
	}
	for _, tk := range labeled {
		if tk.Key.Equal(key) {
			return tk.Label
		}
	}
	return ""
}

// signerReadout is how a verified release's signer is read
// out: the key's recorded name when it has one, and its
// fingerprint either way.
func signerReadout(key ed25519.PublicKey) string {
	if name := signerName(key); name != "" {
		return name + ", " + releasesig.Fingerprint(key)
	}
	return releasesig.Fingerprint(key)
}

// reportProviderCheck reads out one provider consultation to
// w, in the package manager's idiom: the provider's name, the
// endpoint it was asked at, and what it found, the version of
// the genuine manifest it served or that it had no usable
// release. The checks themselves happen in
// fetchProviderManifest; this only reports their outcome.
func reportProviderCheck(w io.Writer, provider string, m releaseManifest, err error) {
	if w == nil {
		return
	}
	found := "no usable release"
	if err == nil {
		found = "v" + strings.TrimPrefix(m.Version, "v")
	}
	fmt.Fprintf(w, "%-10s%s    %s\n", provider, providerEndpoint(provider), found)
}

// providerEndpoint is the address a provider is read out as
// being asked at: the root its releases are listed from.
func providerEndpoint(provider string) string {
	switch provider {
	case "github":
		return githubAPIBase() + "/repos/" + updateGitHubRepo()
	case "gitlab":
		return updateAPIBase() + "/projects/" + url.PathEscape(updateProject())
	case "forgejo":
		return forgejoAPIBase() + "/repos/" + updateForgejoRepo()
	case "mirror":
		return updateMirrorBase()
	}
	return ""
}

// fetchReleaseManifest downloads the manifest for arch from the
// release channel (the dev channel when dev is set), checks its
// signature, and returns it parsed with the name of the provider
// that served it, the signer its signature names, and the
// address of the binary it describes.
// Each provider consulted is read out to w as it is checked.
//
// An install that names one or more providers walks those, in
// the order named. An install that names none walks the
// fallback list: GitHub, GitLab, Forgejo and the static mirror
// are each asked for the channel's release, in that order, and
// the newest genuine manifest among them wins, so the mirror,
// listed last, supplies the release only on a tie it cannot
// win or when the forges produced nothing genuine. A source
// that has no such release, or cannot be reached, is passed
// over; a source that answers with a release whose signature
// does not check out stops the walk, because that is not a
// source being down, it is a forgery being offered.
func fetchReleaseManifest(ctx context.Context, w io.Writer, arch string, dev bool) (releaseManifest, string, string, string, error) {
	if providers := updateProviders(); len(providers) > 0 {
		return walkProviders(ctx, w, providers, arch, dev)
	}
	return walkProviders(ctx, w, []string{"github", "gitlab", "forgejo", "mirror"}, arch, dev)
}

// walkProviders asks each named provider for the channel's
// release, in the order given, and returns the newest genuine
// manifest among them, with the name of the provider that
// served it: a tie on version goes to the earlier provider
// asked, and the winning release's own binary address comes
// back with its manifest. A refusal aborts the walk. When no
// provider answers, the first provider's error stands for the
// rest.
func walkProviders(ctx context.Context, w io.Writer, providers []string, arch string, dev bool) (releaseManifest, string, string, string, error) {
	var best releaseManifest
	var bestProvider string
	var bestSigner string
	var bestBinary string
	var firstErr error
	found := false
	for _, provider := range providers {
		if ctx.Err() != nil && found {
			break
		}
		pctx, pcancel := context.WithTimeout(ctx, providerCheckTimeout)
		m, signer, binaryURL, err := fetchProviderManifest(pctx, provider, arch, dev)
		pcancel()
		reportProviderCheck(w, provider, m, err)
		if err != nil {
			if _, ok := errors.AsType[*refusal](err); ok {
				return best, "", "", "", err
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !found || compareVersions(m.Version, best.Version) > 0 {
			best, bestProvider, bestSigner, bestBinary, found = m, provider, signer, binaryURL, true
		}
	}
	if found {
		return best, bestProvider, bestSigner, bestBinary, nil
	}
	return best, "", "", "", firstErr
}

// fetchProviderManifest is fetchReleaseManifest against one
// named provider.
func fetchProviderManifest(ctx context.Context, provider string, arch string, dev bool) (releaseManifest, string, string, error) {
	var m releaseManifest
	manifestURL, sigURL, binaryURL, err := providerAssets(ctx, provider, arch, dev)
	if err != nil {
		return m, "", "", err
	}
	raw, err := fetchReleaseFile(ctx, manifestURL, releasesig.MaxManifestBytes)
	if err != nil {
		return m, "", "", err
	}
	var signer string
	if sigURL == "" {
		// A combined latest.json carries its own signature.
		if m, signer, err = openReleaseBundle(raw, arch); err != nil {
			return m, "", "", err
		}
	} else {
		signer, err = verifyReleaseSignature(ctx, raw, sigURL)
		if err != nil {
			return m, "", "", err
		}
		// Only now is the manifest read. Nothing in it is acted on, or
		// even parsed, before its signature has been checked, and what is
		// parsed is the very bytes that were signed.
		if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&m); err != nil {
			return m, "", "", errors.New("the update information couldn't be read")
		}
	}
	m.SHA256 = strings.ToLower(strings.TrimSpace(m.SHA256))
	if _, err := hex.DecodeString(m.SHA256); err != nil || len(m.SHA256) != sha256.Size*2 {
		return m, "", "", errors.New("the update information couldn't be read")
	}
	if strings.TrimSpace(m.Version) == "" {
		return m, "", "", errors.New("the update information couldn't be read")
	}
	// The signature covers the kind of computer too, so a genuine
	// manifest for another kind is not accepted in this one's place.
	if m.Arch != arch {
		return m, "", "", fmt.Errorf("the update information is for %q computers, not %q", m.Arch, arch)
	}
	return m, signer, binaryURL, nil
}

// runReleaseUpdate implements the release-channel forms of
// -update (`-update`, `-update -arm64`, `-update -x86`): check
// the manifest for arch and its signature, and only when it is
// genuine and names a newer version download, verify, and install
// it. With dev=true it pulls the latest -dev tagged release
// instead of the main channel.
func runReleaseUpdate(current, target, arch string, stdout, stderr io.Writer, dev bool) int {
	if _, _, ok := executableKindForPlatform(arch); !ok {
		fmt.Fprintf(stderr, "EveSynapse doesn't publish builds for %q computers. Nothing was changed.\n", arch)
		return 2
	}
	if err := loadInstallEnv(target); err != nil {
		fmt.Fprintf(stderr, "Couldn't read the install's .env file: %v\nNothing was changed.\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Checking for updates… you're on %s.\n", current)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	m, provider, signer, source, err := fetchReleaseManifest(ctx, stdout, arch, dev)
	cancel()
	if err != nil {
		if refused, ok := errors.AsType[*refusal](err); ok {
			fmt.Fprintf(stderr, "Update refused: %s\nNothing was changed.\n", refused.why)
			return 1
		}
		fmt.Fprintf(stderr, "Couldn't check for updates: %v\nNothing was changed.\n", err)
		return 1
	}
	latest := "v" + strings.TrimPrefix(m.Version, "v")
	// The release channel only ever installs releases. Should a
	// development build be published as the latest release by
	// mistake, it is left alone here rather than installed onto a
	// production box; -update -dev is the way to follow those.
	if !dev && versionIsPrerelease(m.Version) {
		fmt.Fprintf(stdout, "The newest published build (%s) is a development build, which a plain -update doesn't install. You're staying on %s.\n", latest, current)
		return 0
	}
	if compareVersions(m.Version, current) <= 0 {
		fmt.Fprintf(stdout, "You're up to date: %s is the latest version.\n", current)
		return 0
	}
	fmt.Fprintf(stdout, "A new version is available: %s.\n", latest)
	fmt.Fprintf(stdout, "Signature verified: %s\n", signer)
	display := &downloadDisplay{w: stdout, name: platformBinaryName(arch), from: provider}
	sizeCtx, sizeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if size, serr := downloadSize(sizeCtx, source); serr == nil {
		display.total = size
	}
	sizeCancel()
	if code := installUpdate(target, source, m.SHA256, arch, stdout, stderr, display); code != 0 {
		return code
	}
	if got, ok := installedVersion(target); ok {
		fmt.Fprintf(stdout, "EveSynapse is now on %s.\n", got)
	} else {
		fmt.Fprintf(stdout, "EveSynapse is now on %s.\n", latest)
	}
	return 0
}

// installedVersion runs the freshly installed binary's -version
// mode and returns what it reports, so an update reads its own
// new version back instead of trusting the download.
func installedVersion(target string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, target, "-version").Output()
	if err != nil {
		return "", false
	}
	v := strings.TrimSpace(string(out))
	if v == "" || !strings.HasPrefix(v, "v") {
		return "", false
	}
	return v, true
}

// Run implements `evesynapse -update`. It never starts the server
// and never touches the database. current is the version of the
// program doing the updating: what the release channel's newest
// build is compared against.
func Run(current string, args []string, stdout, stderr io.Writer) int {
	target, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "Couldn't work out where EveSynapse lives: %v\n", err)
		return 1
	}
	return runUpdate(current, target, args, stdout, stderr)
}

func runUpdate(current, target string, args []string, stdout, stderr io.Writer) int {
	// Release-channel forms first: no argument (this computer's
	// own kind) or a single arch flag. The -dev flag pulls from
	// the dev branch releases (tags ending in -dev). Everything
	// else keeps the original explicit-address form below.
	dev := false
	filtered := make([]string, 0, len(args))
	for _, a := range args {
		if a == "-dev" {
			dev = true
			continue
		}
		filtered = append(filtered, a)
	}
	args = filtered
	if len(args) == 0 {
		return runReleaseUpdate(current, target, ownReleasePlatform(), stdout, stderr, dev)
	}
	if len(args) == 1 {
		if arch := parseArchArg(args[0]); arch != "" {
			return runReleaseUpdate(current, target, platformForArch(arch), stdout, stderr, dev)
		}
	}
	if len(args) > 2 {
		fmt.Fprintln(stderr, "Usage: evesynapse -update [-dev] [-arm64|-x86] or evesynapse -update <download address> <checksum> or evesynapse -update <file> [checksum]")
		fmt.Fprintln(stderr, "The -arm64 and -x86 flags pick the CPU kind for this operating system.")
		return 2
	}
	source := args[0]
	wantHash := ""
	if len(args) == 2 {
		wantHash = strings.ToLower(strings.TrimSpace(args[1]))
		if _, err := hex.DecodeString(wantHash); err != nil || len(wantHash) != sha256.Size*2 {
			fmt.Fprintln(stderr, "That checksum doesn't look right. It should be 64 characters of 0-9 and a-f. Nothing was changed.")
			return 2
		}
	}
	// This runs as root and replaces the program root runs, so a
	// build fetched over the network is only ever installed against
	// a checksum the operator supplies: without one, whatever the
	// address answered with, over plain http, whatever anyone on
	// the path answered with, would be installed. A file already
	// on this computer is the operator's own and needs none.
	if updateSourceIsRemote(source) && wantHash == "" {
		fmt.Fprintln(stderr, "A download address needs the checksum published with that build, so the download can be checked before it is installed:\n  evesynapse -update <download address> <sha256>\nNothing was changed.")
		return 2
	}
	// The build has to be one this computer can run: the same kind
	// as the program doing the updating.
	platform := ownReleasePlatform()
	if _, _, ok := executableKindForPlatform(platform); !ok {
		fmt.Fprintf(stderr, "EveSynapse doesn't publish builds for %q computers. Nothing was changed.\n", platform)
		return 2
	}

	return installUpdate(target, source, wantHash, platform, stdout, stderr, nil)
}

// updateSourceIsRemote reports whether an explicit update source
// is a network address rather than a file on this computer.
func updateSourceIsRemote(source string) bool {
	u, err := url.Parse(source)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https")
}

// downloadDisplay is the release channel's download read-out,
// in the package manager's idiom: the total size and the Get
// line before the fetch, progress lines while it runs. The
// explicit-address form passes none and keeps the plain
// "Downloading the update…" line.
type downloadDisplay struct {
	w     io.Writer
	name  string // the artifact's file name: evesynapse-arm64
	from  string // the provider the release came from, as configured
	total int64  // the download's size in bytes, 0 while unknown
}

// printHeader reads out a download before it starts: its total
// size when that is known, then the Get line.
func (d *downloadDisplay) printHeader() {
	if d.total > 0 {
		fmt.Fprintf(d.w, "\nTotal download size: %s\n", formatBytes(d.total))
		fmt.Fprintf(d.w, "Get: %s from %s [%s]\n", d.name, d.from, formatBytes(d.total))
		return
	}
	fmt.Fprintf(d.w, "Get: %s from %s\n", d.name, d.from)
}

// downloadSize asks a release file's server how large the file
// is, for the read-out's total. A server that will not say is
// not an error: the download proceeds and the read-out goes
// without the total.
func downloadSize(ctx context.Context, fileURL string) (int64, error) {
	u, err := url.Parse(fileURL)
	if err != nil {
		return 0, err
	}
	if err := validateUpdateURL(u); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, fileURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "EveSynapse-Updater")
	client := newUpdateHTTPClient(30 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("the update server answered %s", resp.Status)
	}
	if resp.ContentLength <= 0 {
		return 0, errors.New("the update server did not give the download's size")
	}
	return resp.ContentLength, nil
}

// formatBytes sizes a download the way the read-out does: MiB
// with one decimal.
func formatBytes(n int64) string {
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// progressInterval bounds how often the download read-out
// prints a progress line; the last line always prints, so the
// read-out ends on the completed state.
const progressInterval = 250 * time.Millisecond

// progressReader counts a download through and reads out its
// progress as it goes: the share done, the bytes moved against
// the total, and the speed, apt's bracketed line.
type progressReader struct {
	r     io.Reader
	d     *downloadDisplay
	done  int64
	start time.Time
	last  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if now := time.Now(); err == io.EOF || now.Sub(p.last) >= progressInterval {
		p.last = now
		p.print(now)
	}
	return n, err
}

func (p *progressReader) print(now time.Time) {
	d := p.d
	speed := 0.0
	if elapsed := now.Sub(p.start).Seconds(); elapsed > 0 {
		speed = float64(p.done) / elapsed / (1 << 20)
	}
	if d.total > 0 {
		fmt.Fprintf(d.w, "%3d%% [%s %.1f/%.1f MiB] %.1f MB/s\n",
			p.done*100/d.total, d.name, float64(p.done)/(1<<20), float64(d.total)/(1<<20), speed)
		return
	}
	fmt.Fprintf(d.w, "     [%s %s] %.1f MB/s\n", d.name, formatBytes(p.done), speed)
}

// installUpdate downloads source, verifies it (size, program
// kind, checksum when wantHash is set), swaps it into place at
// target, and asks the running server to restart onto it.
// Shared by the explicit-address and release-channel forms;
// the release channel passes its download read-out as display.
func installUpdate(target, source, wantHash string, platform string, stdout, stderr io.Writer, display *downloadDisplay) int {
	dir := filepath.Dir(target)
	tmpPath := filepath.Join(dir, fmt.Sprintf(".evesynapse.update-%d", os.Getpid()))
	defer os.Remove(tmpPath) // no-op once the temp file has been renamed into place

	if display != nil {
		display.printHeader()
	} else {
		fmt.Fprintln(stdout, "Downloading the update…")
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateDownloadTimeout)
	defer cancel()
	if err := fetchUpdate(ctx, source, tmpPath, display); err != nil {
		fmt.Fprintf(stderr, "Couldn't download the update: %v\nNothing was changed.\n", err)
		return 1
	}

	info, err := os.Stat(tmpPath)
	if err != nil {
		fmt.Fprintf(stderr, "Couldn't check the downloaded file: %v\nNothing was changed.\n", err)
		return 1
	}
	if info.Size() < updateMinBytes {
		fmt.Fprintln(stderr, "The download is too small to be the EveSynapse program. It may not have downloaded properly. Nothing was changed.")
		return 1
	}
	if err := verifyExecutable(tmpPath, platform); err != nil {
		fmt.Fprintf(stderr, "%v\nNothing was changed.\n", err)
		return 1
	}
	if wantHash != "" {
		gotHash, err := sha256FileHex(tmpPath)
		if err != nil {
			fmt.Fprintf(stderr, "Couldn't check the downloaded file: %v\nNothing was changed.\n", err)
			return 1
		}
		if gotHash != wantHash {
			fmt.Fprintln(stderr, "The downloaded file doesn't match the checksum that came with it. It may have been damaged on the way. Nothing was changed.")
			return 1
		}
		fmt.Fprintln(stdout, "Download verified against its checksum.")
	}

	if err := os.Chmod(tmpPath, 0o755); err != nil {
		fmt.Fprintf(stderr, "Couldn't prepare the new version: %v\nNothing was changed.\n", err)
		return 1
	}
	if err := swapExecutable(tmpPath, target, platform); err != nil {
		fmt.Fprintf(stderr, "Couldn't install the new version: %v\nThe current version is still in place.\n", err)
		return 1
	}
	syncDir(dir)
	if platformOS(platform) == "linux" {
		relabelExecutable(target)
		ensureRuntimeDir(stdout)
	}

	restartAfterSwap(stdout, dir, target, platform)
	return 0
}

// swapExecutable moves the downloaded build into place at
// target. On Linux and macOS a rename does it. On Windows the
// running program cannot be replaced in place: the old copy is
// renamed aside first, then the new one moves in, and the old
// copy is removed when nothing still holds it. A failure
// moving the new one in puts the old copy back, so a failed
// swap still leaves a working program.
func swapExecutable(tmpPath, target, platform string) error {
	if platformOS(platform) != "windows" {
		return os.Rename(tmpPath, target)
	}
	oldPath := target + ".old"
	_ = os.Remove(oldPath) // a leftover from an earlier update
	if err := os.Rename(target, oldPath); err != nil {
		if os.IsNotExist(err) {
			return os.Rename(tmpPath, target)
		}
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Rename(oldPath, target)
		return err
	}
	_ = os.Remove(oldPath) // still held while the old server runs; best effort
	return nil
}

// restartAfterSwap asks the running server to restart onto the
// new build, in the way the platform supports, and reads out
// what happened. On Linux the pidfile names the server, the
// updater signals it, and the service manager brings the new
// build up. Windows and macOS have no service manager the
// updater can rely on, so there the update is installed and
// the operator is told plainly to restart EveSynapse: taking
// down a running server the updater cannot bring back would
// leave it down, not updated.
func restartAfterSwap(stdout io.Writer, dir, target, platform string) {
	if platformOS(platform) != "linux" {
		fmt.Fprintln(stdout, "Update installed. Restart EveSynapse to start the new version: nothing on this system restarts it on its own.")
		return
	}

	if pid, pidPath, ok := pidfile.FindLive(pidfile.Candidates(dir)); ok {
		fmt.Fprintln(stdout, "Update installed.")
		if !pidfile.ProcessCheck(pid, target) {
			fmt.Fprintf(stdout, "The pidfile %s names process %d, which isn't EveSynapse, so nothing was signalled. Restart EveSynapse yourself to start the new version (sudo systemctl restart evesynapse).\n", pidPath, pid)
			return
		}
		if pidfile.SignalRestart(pid, pidPath, updateRestartWait) {
			fmt.Fprintln(stdout, "EveSynapse is restarting on the new version.")
		} else {
			fmt.Fprintln(stdout, "EveSynapse is still finishing up. It will pick up the new version when it next restarts.")
		}
		return
	}

	if pid, ok := pidfile.FindProcess(target); ok {
		fmt.Fprintln(stdout, "Update installed.")
		if pidfile.SignalRestart(pid, "", updateRestartWait) {
			fmt.Fprintln(stdout, "EveSynapse is restarting on the new version.")
		} else {
			fmt.Fprintln(stdout, "EveSynapse is still finishing up. It will pick up the new version when it next restarts.")
		}
		return
	}

	fmt.Fprintln(stdout, "Update installed. EveSynapse isn't running right now. The new version will be in place next time it starts.")
}

func ensureRuntimeDir(w io.Writer) {
	if os.Geteuid() != 0 {
		return
	}
	const runDir = "/run/evesynapse"
	const unitFile = "/etc/systemd/system/evesynapse.service"

	serviceUser := "evesynapse"
	if data, err := os.ReadFile(unitFile); err == nil {
		content := string(data)
		for line := range strings.SplitSeq(content, "\n") {
			line = strings.TrimSpace(line)
			if after, ok := strings.CutPrefix(line, "User="); ok {
				if u := strings.TrimSpace(after); u != "" {
					serviceUser = u
				}
				break
			}
		}
		if !strings.Contains(content, "RuntimeDirectory=") {
			fmt.Fprintln(w, "Notice: /etc/systemd/system/evesynapse.service is missing 'RuntimeDirectory=evesynapse'. Updating the unit file or re-running the EveSynapse installer is recommended.")
		}
	}

	if u, err := user.Lookup(serviceUser); err == nil {
		if uid, err := strconv.Atoi(u.Uid); err == nil {
			if gid, err := strconv.Atoi(u.Gid); err == nil {
				if fi, lerr := os.Lstat(runDir); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
					return
				}
				if err := os.MkdirAll(runDir, 0o755); err == nil {
					if fi, lerr := os.Lstat(runDir); lerr == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
						_ = os.Chown(runDir, uid, gid)
						_ = os.Chmod(runDir, 0o755)
					}
				}
			}
		}
	}
}

// fetchUpdate copies source (an http/https URL, a file:// URL,
// or a plain local path) into dstPath, streaming so even a slow
// link never holds the build in memory. A display is read out
// progress against as the bytes move.
func fetchUpdate(ctx context.Context, source, dstPath string, display *downloadDisplay) error {
	out, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()

	var body io.Reader
	if u, perr := url.Parse(source); perr == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if err := validateUpdateURL(u); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "EveSynapse-Updater")
		resp, err := newUpdateHTTPClient(0).Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("the server answered %s", resp.Status)
		}
		if resp.ContentLength > updateMaxBytes {
			return fmt.Errorf("the download is larger than %d MB", updateMaxBytes>>20)
		}
		if display != nil && display.total <= 0 && resp.ContentLength > 0 {
			display.total = resp.ContentLength
		}
		body = resp.Body
	} else {
		path := source
		if u, perr := url.Parse(source); perr == nil && u.Scheme == "file" {
			if u.Host != "" && u.Host != "localhost" {
				return fmt.Errorf("%q isn't a file on this computer", source)
			}
			path = u.Path
		} else if strings.Contains(source, "://") {
			return fmt.Errorf("%q isn't a download address EveSynapse understands", source)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		body = in
	}

	if display != nil {
		body = &progressReader{r: body, d: display, start: time.Now()}
	}
	written, err := io.Copy(out, io.LimitReader(body, updateMaxBytes+1))
	if err != nil {
		return err
	}
	if written > updateMaxBytes {
		return fmt.Errorf("the download is larger than %d MB", updateMaxBytes>>20)
	}
	return out.Sync()
}

// verifyExecutable checks that path is a program for the
// platform key: an ELF program on Linux, a PE on Windows, a
// Mach-O on macOS, built for the key's CPU kind. It is the one
// check that keeps a wrong download (error page, build for
// another kind of computer) from ever replacing the working
// copy.
func verifyExecutable(path, platform string) error {
	format, machine, ok := executableKindForPlatform(platform)
	if !ok {
		return fmt.Errorf("EveSynapse doesn't publish builds for %q computers", platform)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	switch format {
	case "pe":
		return verifyPE(f, uint16(machine))
	case "macho":
		return verifyMachO(f, machine)
	default:
		return verifyELF(f, uint16(machine))
	}
}

// verifyELF checks that f is an ELF program built for the
// given machine kind.
func verifyELF(f *os.File, wantMachine uint16) error {
	var hdr [20]byte
	if _, err := f.ReadAt(hdr[:], 0); err != nil {
		return errors.New("the download isn't a complete program file")
	}
	if hdr[0] != 0x7f || hdr[1] != 'E' || hdr[2] != 'L' || hdr[3] != 'F' {
		return errors.New("the download isn't an EveSynapse program; it may be an error page instead of the update")
	}
	if machine := binary.LittleEndian.Uint16(hdr[18:20]); machine != wantMachine {
		return errors.New("the download was built for a different kind of computer, so it wouldn't run here")
	}
	return nil
}

// verifyPE checks that f is a PE program (a Windows .exe)
// built for the given COFF machine kind: the MZ header, the
// PE signature at the offset the DOS header names, and the
// machine in the COFF header after it.
func verifyPE(f *os.File, wantMachine uint16) error {
	var dos [64]byte
	if _, err := f.ReadAt(dos[:], 0); err != nil {
		return errors.New("the download isn't a complete program file")
	}
	if dos[0] != 'M' || dos[1] != 'Z' {
		return errors.New("the download isn't an EveSynapse program; it may be an error page instead of the update")
	}
	peOff := binary.LittleEndian.Uint32(dos[60:64])
	if peOff < 64 || peOff > 1<<20 {
		return errors.New("the download isn't a Windows program file")
	}
	var coff [6]byte
	if _, err := f.ReadAt(coff[:], int64(peOff)); err != nil {
		return errors.New("the download isn't a complete program file")
	}
	if coff[0] != 'P' || coff[1] != 'E' || coff[2] != 0 || coff[3] != 0 {
		return errors.New("the download isn't a Windows program file")
	}
	if machine := binary.LittleEndian.Uint16(coff[4:6]); machine != wantMachine {
		return errors.New("the download was built for a different kind of computer, so it wouldn't run here")
	}
	return nil
}

// verifyMachO checks that f is a Mach-O program built for the
// given CPU type: the 64-bit (or 32-bit) magic and the cputype
// after it. A fat binary, which carries several architectures
// at once, is refused: the release ships one thin build per
// platform.
func verifyMachO(f *os.File, wantCPU uint32) error {
	var hdr [8]byte
	if _, err := f.ReadAt(hdr[:], 0); err != nil {
		return errors.New("the download isn't a complete program file")
	}
	magic := binary.LittleEndian.Uint32(hdr[0:4])
	if magic != 0xfeedfacf && magic != 0xfeedface {
		return errors.New("the download isn't an EveSynapse program; it may be an error page instead of the update")
	}
	if cpu := binary.LittleEndian.Uint32(hdr[4:8]); cpu != wantCPU {
		return errors.New("the download was built for a different kind of computer, so it wouldn't run here")
	}
	return nil
}

// sha256FileHex streams a file's SHA-256 as lowercase hex.
func sha256FileHex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// syncDir flushes a directory entry to disk (best effort): after
// the rename, the new name should survive a power cut too.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// relabelExecutable restores the file's SELinux label where the
// restorecon tool exists (the deployment box runs SELinux in
// enforcing mode, and a freshly downloaded file can carry the
// wrong label for a service to run). Best effort by design: on
// systems without SELinux it silently does nothing.
func relabelExecutable(path string) {
	for _, bin := range []string{"/usr/sbin/restorecon", "/sbin/restorecon"} {
		if fi, err := os.Stat(bin); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			_ = exec.Command(bin, path).Run()
			return
		}
	}
}
