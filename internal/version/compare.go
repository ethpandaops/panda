package version

import (
	"strconv"
	"strings"
)

func IsNewer(local, remote string) bool {
	local = Clean(local)
	remote = Clean(remote)

	if local == "dev" || local == "unknown" || local == "" {
		return remote != "" && remote != "dev" && remote != "unknown"
	}

	localCore, localPre, ok := parseSemver(local)
	if !ok {
		return false
	}

	remoteCore, remotePre, ok := parseSemver(remote)
	if !ok {
		return false
	}

	for i := range 3 {
		if remoteCore[i] > localCore[i] {
			return true
		}

		if remoteCore[i] < localCore[i] {
			return false
		}
	}

	return comparePrerelease(remotePre, localPre) > 0
}

func Clean(v string) string {
	return strings.TrimPrefix(v, "v")
}

func comparePrerelease(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}

	aIDs := strings.Split(a, ".")
	bIDs := strings.Split(b, ".")

	for i := 0; i < len(aIDs) && i < len(bIDs); i++ {
		if c := compareIdentifier(aIDs[i], bIDs[i]); c != 0 {
			return c
		}
	}

	switch {
	case len(aIDs) > len(bIDs):
		return 1
	case len(aIDs) < len(bIDs):
		return -1
	}

	return 0
}

func compareIdentifier(a, b string) int {
	aNum, aErr := strconv.Atoi(a)
	bNum, bErr := strconv.Atoi(b)

	switch {
	case aErr == nil && bErr == nil:
		switch {
		case aNum > bNum:
			return 1
		case aNum < bNum:
			return -1
		}

		return 0
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

func parseSemver(v string) (core [3]int, prerelease string, ok bool) {
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}

	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		prerelease = v[idx+1:]
		v = v[:idx]
	}

	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return core, "", false
	}

	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return core, "", false
		}

		core[i] = n
	}

	return core, prerelease, true
}
