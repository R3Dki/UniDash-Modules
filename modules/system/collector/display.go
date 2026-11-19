package main

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// edid is what a monitor says about itself: maker, name, preferred mode and size.
type edid struct {
	vendor, name   string
	width, height  int
	refresh        float64
	widthMM, hgtMM int
}

func parseEDID(b []byte) (e edid, ok bool) {
	if len(b) < 128 || string(b[:8]) != "\x00\xff\xff\xff\xff\xff\xff\x00" {
		return e, false
	}
	if w := int(b[8])<<8 | int(b[9]); w != 0 {
		e.vendor = string([]byte{byte(w>>10&31) + '@', byte(w>>5&31) + '@', byte(w&31) + '@'})
	}
	e.widthMM, e.hgtMM = int(b[21])*10, int(b[22])*10
	for i := 54; i+18 <= 126; i += 18 {
		d := b[i : i+18]
		if d[0] == 0 && d[1] == 0 {
			if d[3] == 0xfc { // monitor name
				name, _, _ := strings.Cut(string(d[5:]), "\n")
				e.name = strings.TrimSpace(name)
			}
			continue
		}
		if e.width != 0 {
			continue
		}
		// the first detailed timing is the preferred mode
		clock := float64(int(d[0])|int(d[1])<<8) * 10000
		e.width, e.height = int(d[2])|int(d[4]&0xf0)<<4, int(d[5])|int(d[7]&0xf0)<<4
		htotal := e.width + (int(d[3]) | int(d[4]&0x0f)<<8)
		vtotal := e.height + (int(d[6]) | int(d[7]&0x0f)<<8)
		if htotal > 0 && vtotal > 0 {
			e.refresh = round(clock/float64(htotal*vtotal), 2)
		}
		if w, h := int(d[12])|int(d[14]&0xf0)<<4, int(d[13])|int(d[14]&0x0f)<<8; w > 0 && h > 0 {
			e.widthMM, e.hgtMM = w, h
		}
	}
	return e, true
}

// displays is each connector with a display on it: its mode and the monitor's name. Empty connectors are left out.
func displays(root string, current map[string]drmMode) []obj {
	var out []obj
	for _, dir := range glob(filepath.Join(root, "sys/class/drm/card*-*")) {
		name := filepath.Base(dir)
		if strings.Contains(name, "-Writeback-") {
			continue
		}
		o := obj{"name": name, "connected": read(filepath.Join(dir, "status")) == "connected"}
		b, _ := os.ReadFile(filepath.Join(dir, "edid"))
		e, haveEDID := parseEDID(b)
		if o["connected"] == true {
			if w, h, ok := strings.Cut(firstLine(read(filepath.Join(dir, "modes"))), "x"); ok {
				o["width"], o["height"] = atoi(w), atoi(strings.TrimRight(h, "ip"))
				if haveEDID && e.width == int(o["width"].(int64)) && e.height == int(o["height"].(int64)) {
					o["refresh"] = e.refresh
				}
			}
			if m, ok := current[name]; ok {
				o["width"], o["height"], o["refresh"] = m.width, m.height, m.refresh
			}
		}
		if haveEDID {
			o.set("monitor", e.name)
			o.set("maker", e.vendor)
			if e.widthMM > 0 && e.hgtMM > 0 {
				o["inches"] = round(math.Hypot(float64(e.widthMM), float64(e.hgtMM))/25.4, 1)
			}
		}
		if o["connected"] == true {
			out = append(out, o)
		}
	}
	return out
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// drmMode is a connector's current mode, as the kernel's mode setting has it.
type drmMode struct {
	width, height int64
	refresh       float64
}

type drmCardRes struct {
	fbs, crtcs, connectors, encoders                     uint64
	countFbs, countCrtcs, countConnectors, countEncoders uint32
	minW, maxW, minH, maxH                               uint32
}

type drmModeInfo struct {
	clock                                         uint32
	hdisplay, hsyncStart, hsyncEnd, htotal, hskew uint16
	vdisplay, vsyncStart, vsyncEnd, vtotal, vscan uint16
	vrefresh, flags, typ                          uint32
	name                                          [32]byte
}

type drmConnector struct {
	encoders, modes, props, propValues                     uint64
	countModes, countProps, countEncoders                  uint32
	encoderID, connectorID, connectorType, connectorTypeID uint32
	connection, mmWidth, mmHeight, subpixel, pad           uint32
}

type drmEncoder struct{ encoderID, encoderType, crtcID, possibleCrtcs, possibleClones uint32 }

type drmCrtc struct {
	setConnectors                                             uint64
	countConnectors, crtcID, fbID, x, y, gammaSize, modeValid uint32
	mode                                                      drmModeInfo
}

// The kernel writes through pointers inside these structs, so they live outside the Go stack, which can move.
var (
	drmConnIDs [256]uint32
	drmOneMode drmModeInfo
)

var connectorTypes = []string{"Unknown", "VGA", "DVI-I", "DVI-D", "DVI-A", "Composite", "SVIDEO", "LVDS",
	"Component", "DIN", "DP", "HDMI-A", "HDMI-B", "TV", "eDP", "Virtual", "DSI", "DPI", "Writeback", "SPI", "USB"}

func drmIoctl(fd int, nr, size uintptr, arg unsafe.Pointer) bool {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), 3<<30|size<<16|'d'<<8|nr, uintptr(arg))
	return e == 0
}

// drmModes asks each /dev/dri card for its connectors' current modes (root, or the video group): sysfs only has
// the preferred one.
func drmModes(root string) map[string]drmMode {
	out := map[string]drmMode{}
	for _, dev := range glob(filepath.Join(root, "dev/dri/card[0-9]*")) {
		fd, err := syscall.Open(dev, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			continue
		}
		card := filepath.Base(dev)
		var res drmCardRes
		if drmIoctl(fd, 0xa0, unsafe.Sizeof(res), unsafe.Pointer(&res)) && res.countConnectors > 0 {
			n := min(res.countConnectors, uint32(len(drmConnIDs)))
			res = drmCardRes{countConnectors: n, connectors: uint64(uintptr(unsafe.Pointer(&drmConnIDs[0])))}
			if drmIoctl(fd, 0xa0, unsafe.Sizeof(res), unsafe.Pointer(&res)) {
				for _, id := range drmConnIDs[:min(n, res.countConnectors)] {
					// one mode slot keeps the kernel from probing the monitor again
					c := drmConnector{connectorID: id, countModes: 1, modes: uint64(uintptr(unsafe.Pointer(&drmOneMode)))}
					if !drmIoctl(fd, 0xa7, unsafe.Sizeof(c), unsafe.Pointer(&c)) || c.connection != 1 || c.encoderID == 0 {
						continue
					}
					enc := drmEncoder{encoderID: c.encoderID}
					if !drmIoctl(fd, 0xa6, unsafe.Sizeof(enc), unsafe.Pointer(&enc)) || enc.crtcID == 0 {
						continue
					}
					crtc := drmCrtc{crtcID: enc.crtcID}
					if !drmIoctl(fd, 0xa1, unsafe.Sizeof(crtc), unsafe.Pointer(&crtc)) || crtc.modeValid == 0 {
						continue
					}
					m := crtc.mode
					typ := "Unknown"
					if int(c.connectorType) < len(connectorTypes) {
						typ = connectorTypes[c.connectorType]
					}
					d := drmMode{width: int64(m.hdisplay), height: int64(m.vdisplay), refresh: float64(m.vrefresh)}
					if m.htotal > 0 && m.vtotal > 0 {
						d.refresh = round(float64(m.clock)*1000/(float64(m.htotal)*float64(m.vtotal)), 2)
					}
					out[card+"-"+typ+"-"+strconv.Itoa(int(c.connectorTypeID))] = d
				}
			}
		}
		syscall.Close(fd)
	}
	return out
}
