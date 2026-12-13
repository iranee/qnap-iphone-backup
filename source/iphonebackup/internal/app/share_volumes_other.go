//go:build !linux

package app

func filesystemUsage(string) (total, free uint64, ok bool) { return 0, 0, false }
