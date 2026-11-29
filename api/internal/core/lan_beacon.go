package core

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const LANMulticastAddr = "239.255.77.77:41920"

type LANBeacon struct {
	V           int    `json:"v"`
	Kind        string `json:"kind"` // "server" | "desktop"
	DeviceID    string `json:"device_id"`
	Name        string `json:"name"`
	OS          string `json:"os"`
	PublicURL   string `json:"public_url,omitempty"`
	LANHTTPPort int    `json:"lan_http_port,omitempty"`
	LANSFTPPort int    `json:"lan_sftp_port,omitempty"`
	ServerID    string `json:"server_id,omitempty"`
	SignPubKey  string `json:"sign_pubkey,omitempty"`
}

// RunLANBeacon periodically broadcasts this Pock Drive server's LAN presence over
// UDP multicast (239.255.77.77:41920) and local broadcast so Pock Drive desktop apps
// on the same Wi-Fi/LAN auto-discover this server and enable Gigabit LAN Fast-Path.
func (s *Service) RunLANBeacon(ctx context.Context, httpPort int, sftpPortFn func() int, log *slog.Logger) {
	if strings.EqualFold(os.Getenv("DRIVE_LAN_BEACON"), "off") {
		return
	}
	if httpPort <= 0 {
		return
	}
	mcastAddr, err := net.ResolveUDPAddr("udp4", LANMulticastAddr)
	if err != nil {
		return
	}
	bcastAddr, _ := net.ResolveUDPAddr("udp4", "255.255.255.255:41920")

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		if log != nil {
			log.Warn("lan beacon disabled", "err", err)
		}
		return
	}
	defer conn.Close()

	if log != nil {
		log.Info("lan discovery beacon active", "multicast", LANMulticastAddr, "lan_http_port", httpPort)
	}

	sendOnce := func() {
		id, err := s.SignedServerDocument(ctx)
		if err != nil {
			return
		}
		sftpPort := 0
		if sftpPortFn != nil {
			sftpPort = sftpPortFn()
		}
		host, _ := os.Hostname()
		name := strings.TrimSpace(id.DisplayName)
		if name == "" {
			name = "Pock Drive"
		}
		if host != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(strings.Split(host, ".")[0])) {
			name = name + " (" + strings.Split(host, ".")[0] + ")"
		}
		payload, err := json.Marshal(LANBeacon{
			V:           1,
			Kind:        "server",
			DeviceID:    id.ServerID,
			Name:        name,
			OS:          runtime.GOOS,
			PublicURL:   strings.TrimRight(s.PublicURL, "/"),
			LANHTTPPort: httpPort,
			LANSFTPPort: sftpPort,
			ServerID:    id.ServerID,
			SignPubKey:  id.SignPubKey,
		})
		if err != nil {
			return
		}
		_, _ = conn.WriteToUDP(payload, mcastAddr)
		if bcastAddr != nil {
			_, _ = conn.WriteToUDP(payload, bcastAddr)
		}
		// Also send directly on each non-loopback IPv4 interface broadcast for strict home routers
		if ifaces, err := net.Interfaces(); err == nil {
			for _, ifc := range ifaces {
				if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
					continue
				}
				addrs, _ := ifc.Addrs()
				for _, a := range addrs {
					ipn, ok := a.(*net.IPNet)
					if !ok || ipn.IP.To4() == nil || len(ipn.Mask) != 4 {
						continue
					}
					ip4 := ipn.IP.To4()
					bc := net.IPv4(
						ip4[0]|^ipn.Mask[0],
						ip4[1]|^ipn.Mask[1],
						ip4[2]|^ipn.Mask[2],
						ip4[3]|^ipn.Mask[3],
					)
					_, _ = conn.WriteToUDP(payload, &net.UDPAddr{IP: bc, Port: 41920})
				}
			}
		}
	}

	sendOnce()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sendOnce()
		}
	}
}

var _ = strconv.Itoa
