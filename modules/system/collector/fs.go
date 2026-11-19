package main

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type mount struct{ dev, root, mount, fstype, source string }

// mounts reads mountinfo, the later of two mounts on one folder hiding the earlier.
func mounts(root string) []mount {
	var out []mount
	at := map[string]int{}
	for _, l := range lines(filepath.Join(root, "proc/self/mountinfo")) {
		pre, post, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(pre), strings.Fields(post)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		m := mount{dev: f[2], root: unescape(f[3]), mount: unescape(f[4]), fstype: g[0], source: unescape(g[1])}
		if i, ok := at[m.mount]; ok {
			out[i] = m
			continue
		}
		at[m.mount] = len(out)
		out = append(out, m)
	}
	return out
}

// unescape undoes mountinfo's octal escapes: \040 for a space.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var (
	// netFS are filesystems over the network or from a host, kept although they have no block device.
	netFS = map[string]bool{"nfs": true, "nfs4": true, "cifs": true, "smb3": true, "smbfs": true, "ceph": true,
		"glusterfs": true, "9p": true, "virtiofs": true, "zfs": true, "fuseblk": true, "fuse.sshfs": true,
		"fuse.rclone": true, "fuse.mergerfs": true, "fuse.glusterfs": true, "fuse.s3fs": true, "fuse.ceph-fuse": true,
		"fuse.juicefs": true, "fuse.gcsfuse": true, "lustre": true, "beegfs": true, "gpfs": true, "vboxsf": true,
		"prl_fs": true, "fuse.vmhgfs-fuse": true, "drvfs": true}
	// imageFS are read-only images (snaps, live media), always full.
	imageFS = map[string]bool{"squashfs": true, "erofs": true, "devtmpfs": true, "cramfs": true}
	// keepTmpfs are the tmpfs folders people fill up; /run and per-user ones are left out.
	keepTmpfs = map[string]bool{"/tmp": true, "/dev/shm": true}
)

// realMount says whether a mount is a filesystem worth showing: a block device's, a network or host one,
// tmpfs at /tmp or /dev/shm, and / whatever it is (an overlay in a container).
func realMount(m mount) bool {
	switch {
	case m.mount == "/":
		return true
	case m.fstype == "tmpfs":
		return keepTmpfs[m.mount]
	case netFS[m.fstype]:
		return true
	case imageFS[m.fstype]:
		return false
	}
	return strings.HasPrefix(m.source, "/dev/")
}

// realMounts keeps the real ones, one per device (the shortest path: / over its bind mounts and btrfs subvolumes).
func realMounts(all []mount) []mount {
	byDev := map[string]int{}
	var out []mount
	for _, m := range all {
		if !realMount(m) {
			continue
		}
		if i, ok := byDev[m.dev]; ok {
			if len(m.mount) < len(out[i].mount) {
				out[i] = m
			}
			continue
		}
		byDev[m.dev] = len(out)
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].mount < out[j].mount })
	return out
}

// statfs is a variable so tests can fake it.
var statfs = syscall.Statfs

// fsStat asks statfs with a timeout, so a hung network mount can't stop the collector: it's skipped until its
// call returns.
type fsStat struct {
	mu   sync.Mutex
	hung map[string]bool
}

func (s *fsStat) stat(path string, timeout time.Duration) (syscall.Statfs_t, bool) {
	s.mu.Lock()
	if s.hung == nil {
		s.hung = map[string]bool{}
	}
	if s.hung[path] {
		s.mu.Unlock()
		return syscall.Statfs_t{}, false
	}
	s.hung[path] = true
	s.mu.Unlock()
	type result struct {
		st  syscall.Statfs_t
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var st syscall.Statfs_t
		err := statfs(path, &st)
		s.mu.Lock()
		delete(s.hung, path)
		s.mu.Unlock()
		ch <- result{st, err}
	}()
	select {
	case r := <-ch:
		return r.st, r.err == nil
	case <-time.After(timeout):
		return syscall.Statfs_t{}, false
	}
}

// fsSizes is a filesystem's size, used and free (for unprivileged users, as df says) in bytes.
func fsSizes(st syscall.Statfs_t) (size, used, free uint64) {
	bs := uint64(st.Frsize)
	if bs == 0 {
		bs = uint64(st.Bsize)
	}
	return st.Blocks * bs, (st.Blocks - min(st.Bfree, st.Blocks)) * bs, st.Bavail * bs
}

// filesystems is each real mounted filesystem's use; stat answers for paths under the root folder.
func filesystems(root string, s *fsStat) []obj {
	var out []obj
	for _, m := range realMounts(mounts(root)) {
		st, ok := s.stat(filepath.Join(root, m.mount), time.Second)
		if !ok || st.Blocks == 0 {
			continue
		}
		size, used, free := fsSizes(st)
		o := obj{"mount": m.mount, "type": m.fstype, "size": size, "used": used, "free": free,
			"use": pct(float64(used), float64(used+free))} // as df: reserved blocks count as full
		o.set("device", m.source)
		if st.Files > 0 {
			o["inodesUse"] = pct(float64(st.Files-min(st.Ffree, st.Files)), float64(st.Files))
		}
		out = append(out, o)
	}
	return out
}
