// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

func detectLocalServiceAddress() (string, error) {
	// Connecting a UDP socket selects a source address without sending packets
	// or requiring a responding peer. This works across macOS, Linux and Windows.
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(1, 1, 1, 1), Port: 53})
	if err == nil {
		address := conn.LocalAddr().(*net.UDPAddr).IP
		_ = conn.Close()
		if isLocalServiceIPv4(address) {
			return address.String(), nil
		}
	}
	addresses, err := localInterfaceAddresses()
	if err != nil {
		return "", fmt.Errorf("detect local service address: %w; specify --host", err)
	}
	return selectLocalInterfaceAddress(addresses)
}

func isLocalServiceIPv4(ip net.IP) bool {
	return ip.To4() != nil && ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

func localInterfaceAddresses() ([]net.IP, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var result []net.IP
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			return nil, err
		}
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err == nil {
				result = append(result, ip)
			}
		}
	}
	return result, nil
}

func selectLocalInterfaceAddress(addresses []net.IP) (string, error) {
	unique := map[string]bool{}
	for _, ip := range addresses {
		if isLocalServiceIPv4(ip) {
			unique[ip.String()] = true
		}
	}
	candidates := make([]string, 0, len(unique))
	for ip := range unique {
		candidates = append(candidates, ip)
	}
	sort.Strings(candidates)
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("no usable local IPv4 address detected; connect a network or specify --host (127.0.0.1 for host-only access)")
	}
	return "", fmt.Errorf("multiple local addresses detected (%s); specify the sandbox-reachable address with --host", strings.Join(candidates, ", "))
}
