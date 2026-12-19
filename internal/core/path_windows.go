package core

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// systemPath is PATH as a newly started program would get it on Windows:
// the machine's value, then the user's, from the registry, with their
// %VARIABLE% references expanded. A process keeps the PATH it started with,
// so a folder added since (an installer, setx, the System dialog) is only
// here. It only reads the registry.
func systemPath() (string, string, error) {
	const from = "the registry's machine and user PATH"
	var parts []string
	for _, k := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`},
		{registry.CURRENT_USER, `Environment`},
	} {
		v, err := registryPath(k.root, k.path)
		if err != nil {
			return "", from, err
		}
		if v != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) == 0 {
		return "", from, errors.New("the registry holds no PATH value")
	}
	return strings.Join(parts, ";"), from, nil
}

// registryPath reads one key's Path value, expanded; "" when it has none.
func registryPath(root registry.Key, path string) (string, error) {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	v, typ, err := key.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if typ == registry.EXPAND_SZ {
		if v, err = registry.ExpandString(v); err != nil {
			return "", err
		}
	}
	return v, nil
}
