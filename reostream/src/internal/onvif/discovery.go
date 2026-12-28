package onvif

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"log"
	"net"
	"strings"
)

// ServeDiscovery responds to ONVIF WS-Discovery multicast Probe messages on
// 239.255.255.250:3702 so NVRs like UniFi Protect auto-discover this server.
func (s *Server) ServeDiscovery(ctx context.Context, onvifPort string) {
	addr, err := net.ResolveUDPAddr("udp4", "239.255.255.250:3702")
	if err != nil {
		return
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, addr)
	if err != nil {
		log.Printf("onvif: ws-discovery listen failed: %v", err)
		return
	}
	s.ServeDiscoveryConn(ctx, conn, onvifPort)
}

// ServeDiscoveryConn serves WS-Discovery on an already-bound multicast UDP
// socket (for example, one opened inside a per-camera network namespace).
func (s *Server) ServeDiscoveryConn(ctx context.Context, conn *net.UDPConn, onvifPort string) {
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	log.Printf("onvif: ws-discovery listening on 239.255.255.250:3702 (%s)", s.Model)
	buf := make([]byte, 8192)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		msg := string(buf[:n])
		if !strings.Contains(msg, "Probe") || strings.Contains(msg, "ProbeMatches") {
			continue
		}
		relatesTo := extractXMLText(buf[:n], "MessageID")
		_, hwAddr, ipv4, _ := s.netInfo("")
		model, serial, _ := s.deviceIdentity("")
		xaddr := fmt.Sprintf("http://%s:%s%s", ipv4, onvifPort, pathDevice)
		sum := sha256.Sum256([]byte("reostream-onvif-" + hwAddr + "-" + serial))
		h := hex.EncodeToString(sum[:16])
		epUUID := fmt.Sprintf("urn:uuid:%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
		msgUUID := fmt.Sprintf("urn:uuid:%s-%s-%s-%s-%s", h[16:24], h[0:4], h[4:8], h[8:12], h[12:24])
		scopes := strings.Join([]string{
			"onvif://www.onvif.org/type/video_encoder",
			"onvif://www.onvif.org/type/audio_encoder",
			"onvif://www.onvif.org/Profile/Streaming",
			"onvif://www.onvif.org/Profile/T",
			"onvif://www.onvif.org/hardware/" + strings.ReplaceAll(model, " ", "_"),
			"onvif://www.onvif.org/name/" + strings.ReplaceAll(model, " ", "_"),
		}, " ")
		replyXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+
			`<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope" xmlns:wsa="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl">`+
			`<env:Header>`+
			`<wsa:MessageID>%s</wsa:MessageID>`+
			`<wsa:RelatesTo>%s</wsa:RelatesTo>`+
			`<wsa:To>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</wsa:To>`+
			`<wsa:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/ProbeMatches</wsa:Action>`+
			`</env:Header>`+
			`<env:Body><d:ProbeMatches><d:ProbeMatch>`+
			`<wsa:EndpointReference><wsa:Address>%s</wsa:Address></wsa:EndpointReference>`+
			`<d:Types>dn:NetworkVideoTransmitter</d:Types>`+
			`<d:Scopes>%s</d:Scopes>`+
			`<d:XAddrs>%s</d:XAddrs>`+
			`<d:MetadataVersion>1</d:MetadataVersion>`+
			`</d:ProbeMatch></d:ProbeMatches></env:Body></env:Envelope>`,
			msgUUID, esc(relatesTo), epUUID, esc(scopes), esc(xaddr))
		_, _ = conn.WriteToUDP([]byte(replyXML), src)
	}
}

func extractXMLText(b []byte, local string) string {
	d := xml.NewDecoder(strings.NewReader(string(b)))
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == local {
			var v string
			if err := d.DecodeElement(&v, &se); err == nil {
				return strings.TrimSpace(v)
			}
		}
	}
}
