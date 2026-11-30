package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const networkStatusLong = `Say where the network's files are, and which of them exist.

  fft network status
  fft network status -o json | jq -r .snapshot.path

It names the snapshot, the journal an interrupted crawl leaves behind (if there
is one, 'fft network snapshot --resume' continues it), the report page, and the
config file. Of the snapshot it reads the header only: when it was taken, by
which fft, and its scope ("all", or "managed" for a crawl that read only the
managed facilities' connections). It sends no request.`

// networkFile is one file `network status` reports on. ModifiedAt and Size are
// left out while the file is not there, so that a missing file has no
// plausible-looking zero date. Size is a pointer so that an existing empty file
// (a journal truncated by a crash) still says size 0.
type networkFile struct {
	Path       string     `json:"path" yaml:"path"`
	Exists     bool       `json:"exists" yaml:"exists"`
	ModifiedAt *time.Time `json:"modifiedAt,omitempty" yaml:"modifiedAt,omitempty"`
	Size       *int64     `json:"size,omitempty" yaml:"size,omitempty"`
	// Info is what the snapshot's header says, for the snapshot only.
	Info *snapshotInfo `json:"info,omitempty" yaml:"info,omitempty"`
}

// snapshotInfo is a snapshot's header. Unreadable says why there is none: a
// file status cannot read is still reported, because the command's job is to
// say what is there.
type snapshotInfo struct {
	CreatedAt     *time.Time `json:"createdAt,omitempty" yaml:"createdAt,omitempty"`
	Scope         string     `json:"scope,omitempty" yaml:"scope,omitempty"`
	FFTVersion    string     `json:"fftVersion,omitempty" yaml:"fftVersion,omitempty"`
	SchemaVersion int        `json:"schemaVersion,omitempty" yaml:"schemaVersion,omitempty"`
	Unreadable    string     `json:"unreadable,omitempty" yaml:"unreadable,omitempty"`
}

// readSnapshotInfo reads the header of the snapshot at path.
func readSnapshotInfo(path string) *snapshotInfo {
	h, err := network.ReadHeader(path)
	if err != nil {
		var se *network.SnapshotError
		if errors.As(err, &se) {
			err = se.Err
		}
		return &snapshotInfo{Unreadable: err.Error()}
	}
	created := h.CreatedAt
	return &snapshotInfo{CreatedAt: &created, Scope: h.ScopeName(), FFTVersion: h.FFTVersion,
		SchemaVersion: h.SchemaVersion}
}

// networkStatus is `network status`'s document. It is what the TUI's Network
// screen reads to know what it can offer, and it exists because the paths are
// decided here, in the command tree: the report's path is otherwise told only in
// a notice, and the snapshot's depends on the project and the cache directory.
type networkStatus struct {
	Snapshot networkFile `json:"snapshot" yaml:"snapshot"`
	Journal  networkFile `json:"journal" yaml:"journal"`
	Report   networkFile `json:"report" yaml:"report"`
	Config   networkFile `json:"config" yaml:"config"`
}

func newNetworkStatusCmd(deps *Deps) *cobra.Command {
	var (
		snapshot   string
		configPath string
	)

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Say where the snapshot, the crawl's journal, the report and the config are",
		Long:  networkStatusLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(_ *cobra.Command, _ []string) error {
			path, err := snapshotPath(deps, snapshot)
			if err != nil {
				return err
			}
			// Absolute, because the config is found from the working directory, and a
			// relative name says nothing to a reader who is not standing in it.
			cfg, err := filepath.Abs(configPath)
			if err != nil {
				return err
			}
			var st networkStatus
			for _, f := range []struct {
				into *networkFile
				path string
			}{
				{&st.Snapshot, path},
				{&st.Journal, path + network.JournalSuffix},
				{&st.Report, reportPathFor(path)},
				{&st.Config, cfg},
			} {
				if *f.into, err = statNetworkFile(f.path); err != nil {
					return err
				}
			}
			if st.Snapshot.Exists {
				st.Snapshot.Info = readSnapshotInfo(st.Snapshot.Path)
			}

			rows := make([][]string, 0, 4)
			for _, r := range []struct {
				what string
				f    networkFile
			}{
				{"snapshot", st.Snapshot}, {"journal", st.Journal}, {"report", st.Report}, {"config", st.Config},
			} {
				state := "missing"
				if r.f.Exists {
					state = r.f.ModifiedAt.Local().Format(time.DateTime)
				}
				switch i := r.f.Info; {
				case i == nil:
				case i.Unreadable != "":
					state += ", unreadable: " + i.Unreadable
				default:
					state += ", scope " + i.Scope
				}
				rows = append(rows, []string{r.what, r.f.Path, state})
			}
			return deps.Printer.Render(output.Rows{Headers: []string{"WHAT", "PATH", "STATE"}, Rows: rows}, st)
		},
	}

	f := cmd.Flags()
	f.StringVar(&snapshot, "snapshot", "", "Report on this snapshot instead of the project's file in the cache directory")
	f.StringVar(&configPath, "config", network.DefaultConfigFile, "The config file to report on")
	return cmd
}

// statNetworkFile reports on path. Only a file that is not there is an answer;
// any other failure to look is an error, since "missing" would be a guess.
func statNetworkFile(path string) (networkFile, error) {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return networkFile{Path: path}, nil
	case err != nil:
		return networkFile{}, err
	}
	mod, size := info.ModTime().UTC(), info.Size()
	return networkFile{Path: path, Exists: true, ModifiedAt: &mod, Size: &size}, nil
}
