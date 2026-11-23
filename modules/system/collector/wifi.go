package main

import (
	"encoding/binary"
	"strings"
	"syscall"
)

// wifiLink is a connected Wi-Fi interface's channel (MHz), sending rate (Mb/s) and signal (dBm).
type wifiLink struct{ freq, rate, signal int64 }

// wifiLinks is each connected Wi-Fi interface's link, from nl80211 (what `iw dev` and `iw dev <name> link` show); no
// privileges needed. Tests fake it.
// shortcut: a Wi-Fi 7 link on several bands at once (MLO) reports its channels per link, so it has none here; read
// NL80211_ATTR_MLO_LINKS when such cards are common.
var wifiLinks = func() map[string]wifiLink {
	s, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, 16) // NETLINK_GENERIC
	if err != nil {
		return nil
	}
	defer syscall.Close(s)
	tv := syscall.Timeval{Sec: 1}
	if syscall.Bind(s, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}) != nil ||
		syscall.SetsockoptTimeval(s, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv) != nil {
		return nil
	}
	fam := 0 // nl80211's id, from the generic netlink controller (GENL_ID_CTRL, CTRL_CMD_GETFAMILY, CTRL_ATTR_FAMILY_NAME)
	for _, a := range genlAsk(s, 0x10, 0, 3, 1, nlAttr(2, append([]byte("nl80211"), 0))) {
		if v := a[1]; len(v) >= 2 { // CTRL_ATTR_FAMILY_ID
			fam = int(binary.NativeEndian.Uint16(v))
		}
	}
	if fam == 0 {
		return nil
	}
	out := map[string]wifiLink{}
	for _, a := range genlAsk(s, fam, syscall.NLM_F_DUMP, 5, 0, nil) { // NL80211_CMD_GET_INTERFACE
		name, freq, idx, typ := a[4], a[38], a[3], a[5] // NL80211_ATTR_IFNAME, _WIPHY_FREQ, _IFINDEX, _IFTYPE
		if len(name) == 0 || len(freq) < 4 {
			continue
		}
		l := wifiLink{freq: int64(binary.NativeEndian.Uint32(freq))}
		if len(idx) >= 4 && len(typ) >= 4 && binary.NativeEndian.Uint32(typ) == 2 { // a client: its one station is the access point
			for _, st := range genlAsk(s, fam, syscall.NLM_F_DUMP, 17, 0, nlAttr(3, idx)) { // NL80211_CMD_GET_STATION
				l.rate, l.signal = staInfo(st[21]) // NL80211_ATTR_STA_INFO
			}
		}
		out[strings.TrimRight(string(name), "\x00")] = l
	}
	return out
}

// staInfo reads a station's sending rate in Mb/s and its signal in dBm from NL80211_ATTR_STA_INFO.
func staInfo(b []byte) (rate, signal int64) {
	info := nlAttrs(b)
	if v := info[7]; len(v) >= 1 { // NL80211_STA_INFO_SIGNAL, a signed byte
		signal = int64(int8(v[0]))
	}
	tx := nlAttrs(info[8])       // NL80211_STA_INFO_TX_BITRATE; its rates are in 100 kb/s
	if v := tx[5]; len(v) >= 4 { // NL80211_RATE_INFO_BITRATE32
		rate = (int64(binary.NativeEndian.Uint32(v)) + 5) / 10
	} else if v := tx[1]; len(v) >= 2 { // NL80211_RATE_INFO_BITRATE
		rate = (int64(binary.NativeEndian.Uint16(v)) + 5) / 10
	}
	return rate, signal
}

// genlAsk sends a generic netlink request and reads its answers, each as its attributes by type.
func genlAsk(s, family int, flags uint16, cmd, version byte, attrs []byte) []map[uint16][]byte {
	msg := make([]byte, 20, 20+len(attrs)) // nlmsghdr, then genlmsghdr
	binary.NativeEndian.PutUint16(msg[4:], uint16(family))
	binary.NativeEndian.PutUint16(msg[6:], syscall.NLM_F_REQUEST|flags)
	binary.NativeEndian.PutUint32(msg[8:], 1)
	msg[16], msg[17] = cmd, version
	msg = append(msg, attrs...)
	binary.NativeEndian.PutUint32(msg, uint32(len(msg)))
	if syscall.Sendto(s, msg, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}) != nil {
		return nil
	}
	var out []map[uint16][]byte
	buf := make([]byte, 1<<16)
	for {
		n, _, err := syscall.Recvfrom(s, buf, 0)
		if err != nil {
			return out
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return out
		}
		for _, m := range msgs {
			if m.Header.Type == syscall.NLMSG_DONE || m.Header.Type == syscall.NLMSG_ERROR {
				return out
			}
			if int(m.Header.Type) == family && len(m.Data) >= 4 {
				out = append(out, nlAttrs(m.Data[4:]))
			}
			if m.Header.Flags&syscall.NLM_F_MULTI == 0 {
				return out
			}
		}
	}
}

// nlAttrs is a netlink message's attributes by type.
func nlAttrs(b []byte) map[uint16][]byte {
	m := map[uint16][]byte{}
	for len(b) >= 4 {
		l := int(binary.NativeEndian.Uint16(b))
		if l < 4 || l > len(b) {
			break
		}
		m[binary.NativeEndian.Uint16(b[2:])&0x3fff] = b[4:l] // without the nested and byte-order flags
		b = b[min(len(b), (l+3)&^3):]
	}
	return m
}

func nlAttr(typ uint16, v []byte) []byte {
	b := make([]byte, 4, 4+len(v)+3)
	binary.NativeEndian.PutUint16(b, uint16(4+len(v)))
	binary.NativeEndian.PutUint16(b[2:], typ)
	b = append(b, v...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}
