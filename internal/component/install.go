package component

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// DefaultRepo is where a first-party component comes from. A short name —
// `fft component install emulator` — resolves here.
const DefaultRepo = "Joessst-Dev/fft-cli"

// githubAPI is GitHub's release endpoint, formatted with the repo and the tag.
const githubAPI = "https://api.github.com"

// Limits on what will be downloaded and unpacked. They are generous enough for a
// component carrying a static Go binary and small enough that a hostile or
// corrupted archive cannot fill the disk before anyone notices.
const (
	maxArchive  = 256 << 20 // 256 MiB
	maxFile     = 256 << 20
	maxFiles    = 2048
	maxChecksum = 1 << 20
	maxRelease  = 4 << 20
)

// File modes inside an installed component. The executable bit is carried over
// from the archive; everything else is normalised, because a tarball's modes are
// whoever built it's business and not something to reproduce faithfully.
const (
	fileMode = 0o644
	execMode = 0o755
)

// Source is where a component is being installed from.
type Source struct {
	// Repo is an owner/repo on GitHub.
	Repo string

	// Version is the release tag, or "" for the latest release.
	Version string

	// Name is the component's expected name, when the spec implied one. It is
	// checked against the manifest in the archive: an install of `emulator` that
	// unpacks something called otherwise is a mismatch worth stopping on.
	Name string

	// Dir is a local directory to install from, which is how a component is
	// developed and how a release archive is installed after being unpacked by hand.
	// It is exclusive with Repo.
	Dir string
}

// String renders the source the way `fft component list` records it.
func (s Source) String() string {
	switch {
	case s.Dir != "":
		return s.Dir
	case s.Version != "":
		return "github.com/" + s.Repo + "@" + s.Version
	default:
		return "github.com/" + s.Repo
	}
}

// ParseSource reads an install spec.
//
// Three forms, in the order a user is likely to type them:
//
//	emulator              a component fft ships, from its own releases
//	owner/repo            somebody else's, latest release
//	owner/repo@v1.2.3     somebody else's, pinned
func ParseSource(spec string) (Source, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return Source{}, errors.New("no component named")
	}

	// A URL is a reasonable thing to paste, and refusing it with the form that does
	// work is better than trying to guess which of its paths is the repository.
	if strings.Contains(spec, "://") {
		return Source{}, fmt.Errorf("%q is a URL: name the repository as owner/repo instead", spec)
	}

	repo, version, _ := strings.Cut(spec, "@")
	repo = strings.TrimSuffix(repo, "/")

	switch strings.Count(repo, "/") {
	case 0:
		if !nameRE.MatchString(repo) {
			return Source{}, fmt.Errorf("%q is neither a component name nor an owner/repo", spec)
		}
		return Source{Repo: DefaultRepo, Version: version, Name: repo}, nil
	case 1:
		owner, name, _ := strings.Cut(repo, "/")
		if owner == "" || name == "" {
			return Source{}, fmt.Errorf("%q is not an owner/repo", spec)
		}
		return Source{Repo: repo, Version: version}, nil
	default:
		return Source{}, fmt.Errorf("%q is not an owner/repo", spec)
	}
}

// Installer downloads, verifies and unpacks components.
//
// It reaches GitHub and nothing else, with its own http.Client: the API client
// carries a bearer token for the tenant, and a release download has no business
// anywhere near it.
type Installer struct {
	root   string
	api    string
	client *http.Client
}

// InstallerOption configures an [Installer].
type InstallerOption func(*Installer)

// WithAPI replaces GitHub's endpoint. Specs point it at an httptest server.
func WithAPI(endpoint string) InstallerOption {
	return func(installer *Installer) { installer.api = strings.TrimRight(endpoint, "/") }
}

// NewInstaller returns an Installer writing into root.
//
// The download client is built here and never overridable: a replaceable client
// would be a way to hand the installer one without the CheckRedirect guard below,
// and specs reach GitHub through WithAPI instead, which keeps the guard in place.
func NewInstaller(root string, options ...InstallerOption) *Installer {
	installer := &Installer{
		root: root,
		api:  githubAPI,
	}

	// No deadline of its own: the caller's context bounds the download, and a
	// component archive on a slow connection is a legitimately long request that a
	// baked-in timeout would cut off for no reason.
	//
	// Every redirect hop is re-checked against allowedURL, not just the initial URL:
	// GitHub serves release bytes via a 302 to *.githubusercontent.com (allowed),
	// but Go's default policy would just as happily follow a 302 to an attacker host
	// on any scheme.
	installer.client = &http.Client{
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			// A custom CheckRedirect replaces the stdlib default entirely, including
			// its len(via) >= 10 stop — so keep that cap, then vet the next hop.
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return installer.allowedURL(request.URL.String())
		},
	}
	for _, option := range options {
		option(installer)
	}
	return installer
}

// Plan is what an install would do, worked out before anything is written.
//
// It exists so the user can be shown the source, the version and the fact that a
// component runs as they do, and can say no — the confirmation is not a formality,
// it is the only point at which a human decides to trust this code.
type Plan struct {
	// Source is where it is coming from.
	Source Source

	// Manifest is what the archive says it is. It is read from the staged, verified
	// archive, so by the time a Plan exists the download has happened and been
	// checked; what has *not* happened is anything to the installed tree.
	Manifest Manifest

	// Dir is where it will be installed.
	Dir string

	// Replaces is the version already installed there, or "" for a fresh install.
	Replaces string

	// Digest is the SHA-256 of the archive, as verified. Empty for a --path install,
	// which has no archive and no checksums file to check it against.
	Digest string

	// Signed reports that the release publishes a cosign signature over its
	// checksums file. fft does not fetch or verify that signature — it only notes
	// its presence, so the user knows one exists to check by hand. See
	// [Plan.Verification], whose wording must not imply fft verified anything.
	Signed bool

	// staged is the unpacked tree, waiting to be renamed into place.
	staged string
}

// Verification is what the user should be told about the trust in this install,
// in one line.
func (p Plan) Verification() string {
	switch {
	case p.Digest == "":
		return "unverified (installed from a local directory)"
	case p.Signed:
		// Not "cosign-signed" as a trust claim: fft checked the sha256 against the
		// release's own checksums.txt (integrity, not authenticity) and did *not*
		// verify the signature. Saying it did would move a cautious user from no to
		// yes on assurance fft never established.
		return fmt.Sprintf("sha256:%s (matches the release checksums; the release also publishes a cosign signature that fft does not verify — check it with: cosign verify-blob)", short(p.Digest))
	default:
		return fmt.Sprintf("sha256:%s (matches the release checksums)", short(p.Digest))
	}
}

func short(digest string) string {
	if len(digest) <= 16 {
		return digest
	}
	return digest[:16]
}

// errDisabled is what installing or removing answers when [EnvRoot] has turned
// components off.
var errDisabled = errors.New("components are disabled: " + EnvRoot + " is set to the empty string")

// Prepare downloads and verifies a component, and stages it, without touching the
// installed tree. Call [Installer.Commit] to finish, or [Installer.Discard] to
// abandon it.
func (i *Installer) Prepare(ctx context.Context, source Source) (Plan, error) {
	if i.root == "" {
		return Plan{}, errDisabled
	}
	if err := os.MkdirAll(i.root, dirMode); err != nil {
		return Plan{}, fmt.Errorf("create %s: %w", i.root, err)
	}

	staged, err := os.MkdirTemp(i.root, ".staging-")
	if err != nil {
		return Plan{}, fmt.Errorf("create a staging directory in %s: %w", i.root, err)
	}

	plan, err := i.stage(ctx, source, staged)
	if err != nil {
		_ = os.RemoveAll(staged)
		return Plan{}, err
	}
	return plan, nil
}

// stage fills the staging directory and reads back what landed in it.
func (i *Installer) stage(ctx context.Context, source Source, staged string) (Plan, error) {
	plan := Plan{Source: source, staged: staged}

	var err error
	if source.Dir != "" {
		err = copyTree(source.Dir, staged)
	} else {
		err = i.fetch(ctx, source, staged, &plan)
	}
	if err != nil {
		return Plan{}, err
	}

	manifest, err := readManifest(staged)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Plan{}, fmt.Errorf("that archive has no %s at its root, so it is not a component", ManifestName)
		}
		return Plan{}, err
	}
	if source.Name != "" && manifest.Name != source.Name {
		return Plan{}, fmt.Errorf("asked for the %q component but the archive contains %q", source.Name, manifest.Name)
	}
	if !installed(staged, manifest.Exec) {
		return Plan{}, fmt.Errorf("the manifest names %q as its executable, and the archive does not contain it", manifest.Exec)
	}

	plan.Manifest = manifest
	plan.Dir = filepath.Join(i.root, manifest.Name)
	if existing, err := readManifest(plan.Dir); err == nil {
		plan.Replaces = existing.Version
	}
	return plan, nil
}

// fetch downloads the release's archive for source, verifies it against the release's
// checksums and unpacks it into staged, noting on plan what it verified.
func (i *Installer) fetch(ctx context.Context, source Source, staged string, plan *Plan) error {
	published, err := i.release(ctx, source)
	if err != nil {
		return err
	}

	asset, err := pickAsset(published, source.Name)
	if err != nil {
		return err
	}
	plan.Signed = published.signed()

	archive, err := i.download(ctx, asset.URL, maxArchive)
	if err != nil {
		return err
	}

	plan.Digest, err = i.verify(ctx, published, asset, archive)
	if err != nil {
		return err
	}
	if err := unpack(asset.Name, archive, staged); err != nil {
		return err
	}
	if source.Version == "" {
		plan.Source.Version = published.TagName
	}
	return nil
}

// Commit moves a staged component into place, replacing whatever was there.
//
// The swap is a rename of one directory over another, in two steps because that is
// as atomic as a directory replacement gets: the old tree is moved aside, the new
// one moved in, and only then is the old one deleted. A crash in the middle leaves
// the component either installed or not — never half of each — and leaves at worst
// a directory called <name>.old-… that the next install cleans up.
func (i *Installer) Commit(plan Plan) (Component, error) {
	if plan.staged == "" {
		return Component{}, errors.New("nothing was staged")
	}
	defer func() { _ = os.RemoveAll(plan.staged) }()

	if err := os.Chmod(plan.staged, dirMode); err != nil {
		return Component{}, fmt.Errorf("set the mode of %s: %w", plan.staged, err)
	}

	// Record where it came from, so `fft component upgrade` knows where to look and
	// `fft component info` can say whose code this is. Written into the staged tree,
	// so the manifest that lands is the manifest that was verified plus this one fact.
	manifest := plan.Manifest
	manifest.Source = plan.Source.String()
	if err := writeManifest(plan.staged, manifest); err != nil {
		return Component{}, err
	}

	old := ""
	if _, err := os.Stat(plan.Dir); err == nil {
		old = fmt.Sprintf("%s.old-%d", plan.Dir, time.Now().UnixNano())
		if err := os.Rename(plan.Dir, old); err != nil {
			return Component{}, fmt.Errorf("move the installed %s aside: %w", manifest.Name, err)
		}
	}

	if err := os.Rename(plan.staged, plan.Dir); err != nil {
		if old != "" {
			// Put back what was working. An upgrade that fails must not also uninstall.
			_ = os.Rename(old, plan.Dir)
		}
		return Component{}, fmt.Errorf("install %s: %w", manifest.Name, err)
	}
	if old != "" {
		_ = os.RemoveAll(old)
	}

	return newComponent(manifest, plan.Dir, false), nil
}

// Discard throws away a staged install.
func (i *Installer) Discard(plan Plan) {
	if plan.staged != "" {
		_ = os.RemoveAll(plan.staged)
	}
}

// Remove uninstalls a component.
//
// It refuses a directory that holds no manifest, for the same reason
// `fft skill install --force` refuses a directory with no SKILL.md: the name comes
// from a shell, where a typo is one keystroke, and fft will not recursively delete
// a directory it cannot prove it put there.
func (i *Installer) Remove(name string) error {
	if i.root == "" {
		return errDisabled
	}
	if !nameRE.MatchString(name) {
		return fmt.Errorf("%q is not a component name", name)
	}

	dir := filepath.Join(i.root, name)
	if _, err := os.Stat(filepath.Join(dir, ManifestName)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s is not an installed component", name)
		}
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}
	return nil
}

// release is the sliver of GitHub's release payload the installer needs.
type release struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// asset is one downloadable file of a release.
type asset struct {
	Name string
	URL  string
}

// signed reports whether the release publishes a cosign signature over its
// checksums file.
//
// GoReleaser signs checksums.txt, not each archive (signs.artifacts: checksum), so
// the signature that exists for a real release is a checksums.txt sidecar — not a
// per-archive .sig. Looking for the latter reported "signed: false" for every
// genuine release and "true" only for a hand-crafted one, which is backwards.
//
// The sidecar's name tracks how cosign is invoked: v0.6.0 on emits a single Sigstore
// bundle (checksums.txt.bundle), earlier releases the split .sig/.pem. Both are
// matched so this stays true across the format change and for older tags.
func (r *release) signed() bool {
	for _, file := range r.Assets {
		switch file.Name {
		case "checksums.txt.bundle",
			"checksums.txt.sig", "checksums.txt.pem",
			"checksums.txt.sigstore", "checksums.txt.sigstore.json":
			return true
		}
	}
	return false
}

// find returns a release asset by exact name.
func (r *release) find(name string) (asset, bool) {
	for _, file := range r.Assets {
		if file.Name == name {
			return asset{Name: file.Name, URL: file.URL}, true
		}
	}
	return asset{}, false
}

// release fetches the release to install from.
func (i *Installer) release(ctx context.Context, source Source) (*release, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", i.api, source.Repo)
	if source.Version != "" {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/tags/%s", i.api, source.Repo, source.Version)
	}

	body, err := i.get(ctx, endpoint, maxRelease, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}

	var published release
	if err := json.Unmarshal(body, &published); err != nil {
		return nil, fmt.Errorf("decode the release of %s: %w", source.Repo, err)
	}
	if len(published.Assets) == 0 {
		return nil, fmt.Errorf("the release %s of %s has no downloadable files", published.TagName, source.Repo)
	}
	return &published, nil
}

// assetSuffix is what this platform's archive is called, following the convention
// GoReleaser produces and this repository's own releases already use.
func assetSuffix() string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("_%s_%s.zip", runtime.GOOS, runtime.GOARCH)
	}
	return fmt.Sprintf("_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
}

// pickAsset chooses this platform's component archive out of a release.
//
// A release holds every platform's archive and, for a repository that ships more
// than one component, every component's. The name narrows it when the spec gave
// one; otherwise there must be exactly one candidate, and an ambiguous release is
// an error that lists what it found rather than a guess.
func pickAsset(published *release, name string) (asset, error) {
	suffix := assetSuffix()

	if name != "" {
		want := fmt.Sprintf("fft-component-%s_%s%s", name, strings.TrimPrefix(published.TagName, "v"), suffix)
		if found, ok := published.find(want); ok {
			return found, nil
		}
	}

	var candidates []asset
	for _, file := range published.Assets {
		if !strings.HasSuffix(file.Name, suffix) || !strings.HasPrefix(file.Name, "fft-component-") {
			continue
		}
		candidates = append(candidates, asset{Name: file.Name, URL: file.URL})
	}

	switch len(candidates) {
	case 1:
		return candidates[0], nil
	case 0:
		return asset{}, fmt.Errorf("the release %s has no component archive for %s/%s",
			published.TagName, runtime.GOOS, runtime.GOARCH)
	default:
		names := make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			names = append(names, strings.TrimSuffix(strings.TrimPrefix(candidate.Name, "fft-component-"), suffix))
		}
		return asset{}, fmt.Errorf("the release %s holds several components (%s): name the one you want",
			published.TagName, strings.Join(names, ", "))
	}
}

// verify checks the archive against the release's checksums file and returns its
// digest.
//
// A release with no checksums file is refused, not installed with a shrug. The
// checksum is the only thing standing between "the release you asked for" and
// "whatever answered", and an installer that skips it when it is inconvenient
// provides no assurance at all — it just moves the failure to a day nobody is
// watching.
func (i *Installer) verify(ctx context.Context, published *release, archiveAsset asset, archive []byte) (string, error) {
	sum := sha256.Sum256(archive)
	digest := hex.EncodeToString(sum[:])

	checksums, ok := published.find("checksums.txt")
	if !ok {
		return "", fmt.Errorf("the release %s publishes no checksums.txt, so %s cannot be verified", published.TagName, archiveAsset.Name)
	}

	body, err := i.get(ctx, checksums.URL, maxChecksum, "")
	if err != nil {
		return "", err
	}

	want, ok := checksumFor(string(body), archiveAsset.Name)
	if !ok {
		return "", fmt.Errorf("checksums.txt of the release %s does not list %s", published.TagName, archiveAsset.Name)
	}
	if want != digest {
		return "", fmt.Errorf("%s does not match its checksum: the release says %s, the download is %s",
			archiveAsset.Name, short(want), short(digest))
	}
	return digest, nil
}

// checksumFor reads one digest out of a `<sha256>  <name>` checksums file.
func checksumFor(body, name string) (string, bool) {
	for line := range strings.Lines(body) {
		digest, file, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		// The separator is two spaces in the usual format and one in some others, and
		// a leading `*` marks a binary file. None of it is worth being strict about.
		if strings.TrimLeft(strings.TrimSpace(file), "*") == name {
			return strings.ToLower(digest), true
		}
	}
	return "", false
}

// download fetches an asset.
func (i *Installer) download(ctx context.Context, location string, limit int64) ([]byte, error) {
	return i.get(ctx, location, limit, "application/octet-stream")
}

// githubDownloadHosts are the hosts a release's asset and checksum URLs may name.
// *.githubusercontent.com is where GitHub actually serves the bytes.
var githubDownloadHosts = map[string]bool{
	"api.github.com":      true,
	"github.com":          true,
	"codeload.github.com": true,
}

// allowedURL refuses a fetch to anywhere but GitHub (or the configured endpoint).
//
// The release JSON is attacker-influenced — a repo owner controls its
// browser_download_url, and a user who runs `fft component install owner/repo`
// against a fork is trusting that fork's release payload. Since checksums.txt is
// fetched the same way, an attacker who could redirect both URLs would control both
// sides of the integrity check. Pinning the fetch to GitHub closes that.
func (i *Installer) allowedURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("parse %s: %w", raw, err)
	}
	host := strings.ToLower(parsed.Hostname())

	// The configured endpoint is allowed on its *own* scheme and host: production is
	// api.github.com over https, and a spec points WithAPI at a loopback httptest
	// server (http) that serves the assets too — pinning that away would mean the
	// tests could not run. Matching the scheme as well as the host is what keeps this
	// from becoming an http bypass: in production api.github.com is https, so a
	// release payload naming http://api.github.com does *not* match and still has to
	// clear the https check below.
	if api, err := url.Parse(i.api); err == nil && api.Host != "" &&
		strings.EqualFold(parsed.Scheme, api.Scheme) && strings.EqualFold(parsed.Host, api.Host) {
		return nil
	}
	if parsed.Scheme != "https" {
		return fmt.Errorf("refusing to fetch %s over %q: release assets must be https", raw, parsed.Scheme)
	}
	if githubDownloadHosts[host] || strings.HasSuffix(host, ".githubusercontent.com") {
		return nil
	}
	return fmt.Errorf("refusing to fetch a release asset from %q: not a GitHub host", host)
}

// get is every HTTP request the installer makes.
func (i *Installer) get(ctx context.Context, location string, limit int64, accept string) ([]byte, error) {
	if err := i.allowedURL(location); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		request.Header.Set("Accept", accept)
	}
	request.Header.Set("User-Agent", "fft")

	response, err := i.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", location, err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("fetch %s: not found", location)
		}
		return nil, fmt.Errorf("fetch %s: %s", location, response.Status)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", location, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("read %s: larger than %d bytes", location, limit)
	}
	return body, nil
}

// writeManifest writes a manifest into a component directory.
func writeManifest(dir string, manifest Manifest) error {
	data, err := marshalManifest(manifest)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), data, fileMode); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Join(dir, ManifestName), err)
	}
	return nil
}

// localPath turns a slash-separated path from inside an archive into an OS path
// relative to the component directory, refusing anything that would land outside it.
//
// This is the zip-slip check, and it is not a formality: an archive is data fetched
// off the internet, and an entry called ../../.ssh/authorized_keys is a file write
// chosen by whoever published it. The checksum proves the archive is the one the
// release names; it proves nothing about what is inside.
//
// It is not the only check: every write goes through an os.Root, which the kernel
// holds to the directory. This one exists to refuse the archive by name, with an
// error that says which entry was hostile, before a single file is written.
func localPath(name string) (string, error) {
	if name == "" || path.IsAbs(name) || strings.Contains(name, `\`) {
		return "", fmt.Errorf("the archive contains %q, which is not a relative path", name)
	}

	clean := path.Clean(name)
	if escapes(clean) {
		return "", fmt.Errorf("the archive contains %q, which would be written outside the component", name)
	}

	relative := filepath.FromSlash(clean)
	// The platform's own answer, for the cases a slash-path check cannot see: a
	// Windows volume name ("C:x") or a reserved device name ("NUL").
	if !filepath.IsLocal(relative) {
		return "", fmt.Errorf("the archive contains %q, which is not a relative path", name)
	}
	return relative, nil
}
