package lock

import (
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
)

// Owner identifies the process holding a write lock.
type Owner struct {
	RunID     string    `json:"run_id"`
	PID       int       `json:"pid"`
	Host      string    `json:"host"`
	Account   string    `json:"account,omitempty"`
	Operation string    `json:"operation"`
	Plan      string    `json:"plan,omitempty"`
	Started   time.Time `json:"started"`
}

// Status reports whether a lock is held and, when trustworthy, by whom.
type Status struct {
	Held              bool   `json:"held"`
	Owner             *Owner `json:"owner,omitempty"`
	MetadataAvailable bool   `json:"metadata_available"`
}

func (r Status) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Write lock held", r.Held))
	if r.Owner != nil {
		p.Fields(output.Field("Operation", r.Owner.Operation), output.Field("Account", r.Owner.Account),
			output.Field("Host", r.Owner.Host), output.Field("Process ID", r.Owner.PID))
	}
	return p.Err()
}

// publishOwner records owner with the current process, generating a run
// identifier and defaulting the operation when they are not supplied.
func publishOwner(file *os.File, owner Owner) error {
	if owner.RunID == "" {
		owner.RunID = rand.Text()
	}
	if owner.Operation == "" {
		owner.Operation = "write"
	}
	owner.PID = os.Getpid()
	owner.Host, _ = os.Hostname()
	owner.Started = time.Now().UTC()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := file.Truncate(0); err != nil {
		return err
	}
	if err := json.NewEncoder(file).Encode(owner); err != nil {
		return err
	}
	return file.Sync()
}

// Inspect makes one nonblocking kernel probe without creating a file,
// changing its contents, waiting, signalling a process or contacting Gramps.
// Metadata alone never proves that its former owner is still running.
func Inspect(path string) (Status, error) {
	file, err := openLockFile(path, false)
	if os.IsNotExist(err) {
		return Status{}, nil
	}
	if err != nil {
		return Status{}, err
	}
	defer func() { _ = file.Close() }()
	acquired, err := tryFileLock(file)
	if err != nil {
		return Status{}, err
	}
	if acquired {
		unlockFile(file)
		return Status{}, nil
	}
	result := Status{Held: true}
	var owner Owner
	data, readErr := io.ReadAll(io.LimitReader(file, (16<<10)+1))
	if readErr == nil && len(data) <= 16<<10 && jsoninput.Decode(data, &owner) == nil && owner.RunID != "" && owner.PID > 0 && owner.Operation != "" {
		result.Owner = &owner
		result.MetadataAvailable = true
	}
	return result, nil
}
