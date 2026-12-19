//go:build !windows

package credential

// unsupportedStore stands for the operating system's credential store on a
// system where tg has none yet: every call fails with ErrUnsupported.
type unsupportedStore struct{}

// OSStore returns the operating system's credential store. On this platform
// there is none yet (Linux has no store without a desktop session's
// Secret Service; Docker mode will use mounted secrets).
func OSStore() Store { return unsupportedStore{} }

func (unsupportedStore) Get(string) (string, error) { return "", ErrUnsupported }
func (unsupportedStore) Set(string, string) error   { return ErrUnsupported }
func (unsupportedStore) Delete(string) error        { return ErrUnsupported }
