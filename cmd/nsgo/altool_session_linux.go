package main

import (
	"bytes"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// sessionProcesses returns the PIDs of live processes in session sid,
// excluding this process and excludePID.
func sessionProcesses(sid, excludePID int) []int {
	if sid <= 0 {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var pids []int
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == self || pid == excludePID {
			continue
		}
		gotSID, err := unix.Getsid(pid)
		if err != nil || gotSID != sid {
			continue
		}
		if linuxProcessDead(pid) {
			continue
		}
		pids = append(pids, pid)
	}
	return pids
}

// linuxProcessDead reports whether pid is gone or already a zombie/dead task
// according to /proc/<pid>/stat.
func linuxProcessDead(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// Format: "<pid> (<comm>) <state> ..."; comm may contain spaces and ')'.
	idx := bytes.LastIndexByte(data, ')')
	if idx < 0 || idx+2 >= len(data) {
		return false
	}
	state := data[idx+2]
	return state == 'Z' || state == 'X' || state == 'x'
}
