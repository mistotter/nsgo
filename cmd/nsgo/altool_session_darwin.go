package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// darwinSZOMB is Darwin's SZOMB process state from <sys/proc.h>.
const darwinSZOMB = 5

// sessionProcesses returns the PIDs of live processes in session sid,
// excluding this process and excludePID.
func sessionProcesses(sid, excludePID int) []int {
	if sid <= 0 {
		return nil
	}
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var pids []int
	for i := range procs {
		pid := int(procs[i].Proc.P_pid)
		if pid <= 0 || pid == self || pid == excludePID {
			continue
		}
		if procs[i].Proc.P_stat == darwinSZOMB {
			continue
		}
		if gotSID, err := unix.Getsid(pid); err == nil && gotSID == sid {
			pids = append(pids, pid)
		}
	}
	return pids
}
