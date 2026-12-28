package onvif

import (
	"fmt"
	"net"
	"strings"
	"time"
)

func (s *Server) netInfo(reqHost string) (ifName, hwAddr, ipv4 string, prefix int) {
	if s.NetInfo != nil {
		ifName, hwAddr, ipv4, prefix = s.NetInfo(reqHost)
		if ifName == "" {
			ifName = "eth0"
		}
		if prefix <= 0 {
			prefix = 24
		}
		if s.HwAddress != "" {
			hwAddr = strings.ToLower(strings.TrimSpace(s.HwAddress))
		}
		if hwAddr == "" {
			hwAddr = "02:00:00:00:00:01"
		}
		if ipv4 == "" {
			host := reqHost
			if h, _, err := net.SplitHostPort(reqHost); err == nil {
				host = h
			}
			if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
				ipv4 = ip.To4().String()
			} else {
				ipv4 = "127.0.0.1"
			}
		}
		return ifName, hwAddr, ipv4, prefix
	}
	ifName = "eth0"
	prefix = 24
	host := reqHost
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		host = h
	}
	reqIP := net.ParseIP(host)

	var fallbackName, fallbackMAC, fallbackIP string
	fallbackPrefix := 24
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
				continue
			}
			mac := strings.ToLower(iface.HardwareAddr.String())
			if mac == "" {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				ipn, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				v4 := ipn.IP.To4()
				if v4 == nil {
					continue
				}
				ones, _ := ipn.Mask.Size()
				if reqIP != nil && v4.Equal(reqIP) {
					ifName, hwAddr, ipv4, prefix = iface.Name, mac, v4.String(), ones
					break
				}
				if fallbackMAC == "" {
					fallbackName, fallbackMAC, fallbackIP, fallbackPrefix = iface.Name, mac, v4.String(), ones
				}
			}
			if hwAddr != "" {
				break
			}
		}
	}
	if hwAddr == "" && fallbackMAC != "" {
		ifName, hwAddr, ipv4, prefix = fallbackName, fallbackMAC, fallbackIP, fallbackPrefix
	}
	if s.HwAddress != "" {
		hwAddr = strings.ToLower(strings.TrimSpace(s.HwAddress))
	}
	if hwAddr == "" {
		hwAddr = "02:00:00:00:00:01"
	}
	if ipv4 == "" {
		if reqIP != nil && reqIP.To4() != nil {
			ipv4 = reqIP.To4().String()
		} else {
			ipv4 = "127.0.0.1"
		}
	}
	return ifName, hwAddr, ipv4, prefix
}

func (s *Server) deviceIdentity(reqHost string) (model, serial, hwAddr string) {
	_, hwAddr, _, _ = s.netInfo(reqHost)
	model = s.Model
	if model == "" {
		model = "reostream"
	}
	serial = s.Serial
	if serial == "" {
		clean := strings.ReplaceAll(hwAddr, ":", "")
		serial = "reostream-" + clean
	}
	return model, serial, hwAddr
}

func (s *Server) device(q *request) bool {
	switch q.op {
	case "GetSystemDateAndTime":
		now := time.Now().UTC()
		reply(q, fmt.Sprintf(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime>`+
			`<tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings>`+
			`<tt:TimeZone><tt:TZ>UTC0</tt:TZ></tt:TimeZone>`+
			`<tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time>`+
			`<tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime>`+
			`</tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`,
			now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day()))
	case "GetServices":
		var b strings.Builder
		b.WriteString(`<tds:GetServicesResponse>`)
		svcs := []struct{ ns, path string }{{nsDevice, pathDevice}, {nsMedia, pathMedia}, {nsPTZ, pathPTZ}}
		if s.Events != nil {
			svcs = append(svcs, struct{ ns, path string }{nsEvents, pathEvents})
		}
		for _, sv := range svcs {
			fmt.Fprintf(&b, `<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s</tds:XAddr>`+
				`<tds:Version><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tds:Version></tds:Service>`, sv.ns, esc(q.xaddr(sv.path)))
		}
		b.WriteString(`</tds:GetServicesResponse>`)
		reply(q, b.String())
	case "GetServiceCapabilities":
		reply(q, `<tds:GetServiceCapabilitiesResponse><tds:Capabilities>`+
			`<tds:Network IPFilter="false" ZeroConfiguration="false" IPVersion6="false" DynDNS="false" Dot11Configuration="false" HostnameFromDHCP="false" NTP="1" DHCPv6="false"/>`+
			`<tds:Security TLS1.0="false" TLS1.1="false" TLS1.2="false" OnboardKeyGeneration="false" AccessPolicyConfig="false" DefaultAccessPolicy="false" Dot1X="false" RemoteUserHandling="false" X.509Token="false" SAMLToken="false" KerberosToken="false" UsernameToken="true" HttpDigest="false" RELToken="false"/>`+
			`<tds:System DiscoveryResolve="false" DiscoveryBye="false" RemoteDiscovery="false" SystemBackup="false" SystemLogging="false" FirmwareUpgrade="false" HttpFirmwareUpgrade="false" HttpSystemBackup="false" HttpSystemLogging="false" HttpSupportInformation="false"/>`+
			`</tds:Capabilities></tds:GetServiceCapabilitiesResponse>`)
	case "GetCapabilities":
		evXML := ""
		if s.Events != nil {
			evXML = `<tt:Events><tt:XAddr>` + esc(q.xaddr(pathEvents)) + `</tt:XAddr>` +
				`<tt:WSSubscriptionPolicySupport>false</tt:WSSubscriptionPolicySupport>` +
				`<tt:WSPullPointSupport>true</tt:WSPullPointSupport>` +
				`<tt:WSPausableSubscriptionManagerInterfaceSupport>false</tt:WSPausableSubscriptionManagerInterfaceSupport>` +
				`</tt:Events>`
		}
		reply(q, `<tds:GetCapabilitiesResponse><tds:Capabilities>`+
			`<tt:Device><tt:XAddr>`+esc(q.xaddr(pathDevice))+`</tt:XAddr>`+
			`<tt:Network><tt:IPFilter>false</tt:IPFilter><tt:ZeroConfiguration>false</tt:ZeroConfiguration><tt:IPVersion6>false</tt:IPVersion6><tt:DynDNS>false</tt:DynDNS></tt:Network>`+
			`<tt:System><tt:DiscoveryResolve>false</tt:DiscoveryResolve><tt:DiscoveryBye>false</tt:DiscoveryBye><tt:RemoteDiscovery>false</tt:RemoteDiscovery><tt:SystemBackup>false</tt:SystemBackup><tt:SystemLogging>false</tt:SystemLogging><tt:FirmwareUpgrade>false</tt:FirmwareUpgrade><tt:SupportedVersions><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tt:SupportedVersions></tt:System>`+
			`<tt:IO><tt:InputConnectors>0</tt:InputConnectors><tt:RelayOutputs>0</tt:RelayOutputs></tt:IO>`+
			`</tt:Device>`+
			evXML+
			`<tt:Media><tt:XAddr>`+esc(q.xaddr(pathMedia))+`</tt:XAddr><tt:StreamingCapabilities>`+
			`<tt:RTPMulticast>false</tt:RTPMulticast><tt:RTP_TCP>true</tt:RTP_TCP><tt:RTP_RTSP_TCP>true</tt:RTP_RTSP_TCP>`+
			`</tt:StreamingCapabilities></tt:Media>`+
			`<tt:PTZ><tt:XAddr>`+esc(q.xaddr(pathPTZ))+`</tt:XAddr></tt:PTZ>`+
			`</tds:Capabilities></tds:GetCapabilitiesResponse>`)
	case "GetDeviceInformation":
		v := s.Version
		if v == "" {
			v = "dev"
		}
		model, serial, _ := s.deviceIdentity(q.r.Host)
		reply(q, `<tds:GetDeviceInformationResponse><tds:Manufacturer>reostream</tds:Manufacturer>`+
			`<tds:Model>`+esc(model)+`</tds:Model><tds:FirmwareVersion>`+esc(v)+`</tds:FirmwareVersion>`+
			`<tds:SerialNumber>`+esc(serial)+`</tds:SerialNumber><tds:HardwareId>`+esc(model)+`</tds:HardwareId>`+
			`</tds:GetDeviceInformationResponse>`)
	case "GetNetworkInterfaces":
		ifName, hwAddr, ipv4, prefix := s.netInfo(q.r.Host)
		reply(q, fmt.Sprintf(`<tds:GetNetworkInterfacesResponse><tds:NetworkInterfaces token="%s">`+
			`<tt:Enabled>true</tt:Enabled>`+
			`<tt:Info><tt:Name>%s</tt:Name><tt:HwAddress>%s</tt:HwAddress><tt:MTU>1500</tt:MTU></tt:Info>`+
			`<tt:IPv4><tt:Enabled>true</tt:Enabled><tt:Config>`+
			`<tt:Manual><tt:Address>%s</tt:Address><tt:PrefixLength>%d</tt:PrefixLength></tt:Manual>`+
			`<tt:DHCP>false</tt:DHCP></tt:Config></tt:IPv4>`+
			`</tds:NetworkInterfaces></tds:GetNetworkInterfacesResponse>`,
			esc(ifName), esc(ifName), esc(hwAddr), esc(ipv4), prefix))
	case "GetScopes":
		model, _, _ := s.deviceIdentity(q.r.Host)
		scopes := []string{
			"onvif://www.onvif.org/type/video_encoder",
			"onvif://www.onvif.org/type/audio_encoder",
			"onvif://www.onvif.org/Profile/Streaming",
			"onvif://www.onvif.org/Profile/T",
			"onvif://www.onvif.org/hardware/" + strings.ReplaceAll(model, " ", "_"),
			"onvif://www.onvif.org/name/" + strings.ReplaceAll(model, " ", "_"),
		}
		var b strings.Builder
		b.WriteString(`<tds:GetScopesResponse>`)
		for _, sc := range scopes {
			fmt.Fprintf(&b, `<tds:Scopes><tt:ScopeDef>Fixed</tt:ScopeDef><tt:ScopeItem>%s</tt:ScopeItem></tds:Scopes>`, esc(sc))
		}
		b.WriteString(`</tds:GetScopesResponse>`)
		reply(q, b.String())
	case "GetHostname":
		model, _, _ := s.deviceIdentity(q.r.Host)
		reply(q, `<tds:GetHostnameResponse><tds:HostnameInformation><tt:FromDHCP>false</tt:FromDHCP><tt:Name>`+esc(model)+`</tt:Name></tds:HostnameInformation></tds:GetHostnameResponse>`)
	case "GetDNS":
		reply(q, `<tds:GetDNSResponse><tds:DNSInformation><tt:FromDHCP>true</tt:FromDHCP></tds:DNSInformation></tds:GetDNSResponse>`)
	case "GetNetworkProtocols":
		reply(q, `<tds:GetNetworkProtocolsResponse>`+
			`<tds:NetworkProtocols><tt:Name>HTTP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>8000</tt:Port></tds:NetworkProtocols>`+
			`<tds:NetworkProtocols><tt:Name>RTSP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>554</tt:Port></tds:NetworkProtocols>`+
			`</tds:GetNetworkProtocolsResponse>`)
	default:
		return false
	}
	return true
}
