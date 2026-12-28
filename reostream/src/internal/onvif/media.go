package onvif

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

func (s *Server) media(q *request) bool {
	switch q.op {
	case "GetServiceCapabilities":
		reply(q, `<trt:GetServiceCapabilitiesResponse><trt:Capabilities SnapshotUri="true" Rotation="false" VideoSourceMode="false" OSD="false">`+
			`<trt:ProfileCapabilities MaximumNumberOfProfiles="8"/>`+
			`<trt:StreamingCapabilities RTPMulticast="false" RTP_TCP="true" RTP_RTSP_TCP="true"/>`+
			`</trt:Capabilities></trt:GetServiceCapabilitiesResponse>`)
	case "GetProfiles":
		var b strings.Builder
		b.WriteString(`<trt:GetProfilesResponse>`)
		for _, p := range s.b.Profiles() {
			b.WriteString(profileXML("trt:Profiles", p))
		}
		b.WriteString(`</trt:GetProfilesResponse>`)
		reply(q, b.String())
	case "GetProfile":
		var in profileToken
		q.decode(&in)
		p, err := s.profile(in.ProfileToken)
		if err != nil {
			fail(q, err)
			return true
		}
		reply(q, `<trt:GetProfileResponse>`+profileXML("trt:Profile", p)+`</trt:GetProfileResponse>`)
	case "GetVideoSources":
		var b strings.Builder
		b.WriteString(`<trt:GetVideoSourcesResponse>`)
		for _, p := range s.b.Profiles() {
			fps := p.FPS
			if fps <= 0 {
				fps = 15
			}
			fmt.Fprintf(&b, `<trt:VideoSources token="%s"><tt:Framerate>%d</tt:Framerate>`+
				`<tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution></trt:VideoSources>`,
				esc(p.Token), fps, p.Width, p.Height)
		}
		b.WriteString(`</trt:GetVideoSourcesResponse>`)
		reply(q, b.String())
	case "GetVideoSourceConfigurations":
		var b strings.Builder
		b.WriteString(`<trt:GetVideoSourceConfigurationsResponse>`)
		for _, p := range s.b.Profiles() {
			t := esc(p.Token)
			fmt.Fprintf(&b, `<trt:Configurations token="%s"><tt:Name>%s</tt:Name><tt:UseCount>1</tt:UseCount>`+
				`<tt:SourceToken>%s</tt:SourceToken><tt:Bounds x="0" y="0" width="%d" height="%d"/></trt:Configurations>`,
				t, t, t, p.Width, p.Height)
		}
		b.WriteString(`</trt:GetVideoSourceConfigurationsResponse>`)
		reply(q, b.String())
	case "GetVideoEncoderConfigurations":
		var b strings.Builder
		b.WriteString(`<trt:GetVideoEncoderConfigurationsResponse>`)
		for _, p := range s.b.Profiles() {
			b.WriteString(videoEncXML("trt:Configurations", p))
		}
		b.WriteString(`</trt:GetVideoEncoderConfigurationsResponse>`)
		reply(q, b.String())
	case "GetVideoEncoderConfiguration":
		var in struct {
			Token string `xml:"ConfigurationToken"`
		}
		q.decode(&in)
		p, err := s.profile(in.Token)
		if err != nil {
			fail(q, err)
			return true
		}
		reply(q, `<trt:GetVideoEncoderConfigurationResponse>`+videoEncXML("trt:Configuration", p)+`</trt:GetVideoEncoderConfigurationResponse>`)
	case "GetVideoEncoderConfigurationOptions":
		var in struct {
			ConfigToken  string `xml:"ConfigurationToken"`
			ProfileToken string `xml:"ProfileToken"`
		}
		q.decode(&in)
		tok := in.ProfileToken
		if tok == "" {
			tok = in.ConfigToken
		}
		p, err := s.profile(tok)
		if err != nil {
			ps := s.b.Profiles()
			if len(ps) == 0 {
				fail(q, err)
				return true
			}
			p = ps[0]
		}
		fps := p.FPS
		if fps <= 0 {
			fps = 20
		}
		reply(q, fmt.Sprintf(`<trt:GetVideoEncoderConfigurationOptionsResponse><trt:Options>`+
			`<tt:QualityRange><tt:Min>1</tt:Min><tt:Max>5</tt:Max></tt:QualityRange>`+
			`<tt:H264><tt:ResolutionsAvailable><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:ResolutionsAvailable>`+
			`<tt:GovLengthRange><tt:Min>1</tt:Min><tt:Max>120</tt:Max></tt:GovLengthRange>`+
			`<tt:FrameRateRange><tt:Min>1</tt:Min><tt:Max>%d</tt:Max></tt:FrameRateRange>`+
			`<tt:EncodingIntervalRange><tt:Min>1</tt:Min><tt:Max>1</tt:Max></tt:EncodingIntervalRange>`+
			`<tt:H264ProfilesSupported>Main</tt:H264ProfilesSupported><tt:H264ProfilesSupported>High</tt:H264ProfilesSupported>`+
			`</tt:H264></trt:Options></trt:GetVideoEncoderConfigurationOptionsResponse>`,
			p.Width, p.Height, fps))
	case "GetAudioSources":
		reply(q, `<trt:GetAudioSourcesResponse><trt:AudioSources token="audio_0"><tt:Channels>1</tt:Channels></trt:AudioSources></trt:GetAudioSourcesResponse>`)
	case "GetAudioEncoderConfigurations":
		reply(q, `<trt:GetAudioEncoderConfigurationsResponse>`+audioEncXML("trt:Configurations")+`</trt:GetAudioEncoderConfigurationsResponse>`)
	case "GetAudioEncoderConfiguration":
		reply(q, `<trt:GetAudioEncoderConfigurationResponse>`+audioEncXML("trt:Configuration")+`</trt:GetAudioEncoderConfigurationResponse>`)
	case "GetStreamUri":
		var in profileToken
		q.decode(&in)
		uri, err := s.b.StreamURI(in.ProfileToken)
		if err != nil {
			fail(q, err)
			return true
		}
		uri = fillHost(uri, q.r.Host)
		reply(q, `<trt:GetStreamUriResponse><trt:MediaUri><tt:Uri>`+esc(uri)+`</tt:Uri>`+
			`<tt:InvalidAfterConnect>false</tt:InvalidAfterConnect><tt:InvalidAfterReboot>false</tt:InvalidAfterReboot>`+
			`<tt:Timeout>PT0S</tt:Timeout></trt:MediaUri></trt:GetStreamUriResponse>`)
	case "GetSnapshotUri":
		var in profileToken
		q.decode(&in)
		if _, err := s.profile(in.ProfileToken); err != nil {
			fail(q, err)
			return true
		}
		uri := q.xaddr("/onvif/snapshot/" + url.PathEscape(in.ProfileToken))
		reply(q, `<trt:GetSnapshotUriResponse><trt:MediaUri><tt:Uri>`+esc(uri)+`</tt:Uri>`+
			`<tt:InvalidAfterConnect>false</tt:InvalidAfterConnect><tt:InvalidAfterReboot>false</tt:InvalidAfterReboot>`+
			`<tt:Timeout>PT0S</tt:Timeout></trt:MediaUri></trt:GetSnapshotUriResponse>`)
	default:
		return false
	}
	return true
}

func videoEncXML(tag string, p Profile) string {
	t := esc(p.Token)
	enc := p.Encoding
	if enc == "" {
		enc = "H264"
	}
	fps := p.FPS
	if fps <= 0 {
		fps = 20
	}
	bitrate := 4096
	if p.Width >= 3000 {
		bitrate = 8192
	} else if p.Width > 0 && p.Width <= 800 {
		bitrate = 512
	}
	extra := ""
	if enc == "H264" {
		extra = `<tt:H264><tt:GovLength>40</tt:GovLength><tt:H264Profile>High</tt:H264Profile></tt:H264>`
	}
	return fmt.Sprintf(`<%s token="%s"><tt:Name>%s</tt:Name><tt:UseCount>1</tt:UseCount>`+
		`<tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution>`+
		`<tt:Quality>5</tt:Quality>`+
		`<tt:RateControl><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:EncodingInterval>1</tt:EncodingInterval><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl>`+
		`%s`+
		`<tt:Multicast><tt:Address><tt:Type>IPv4</tt:Type><tt:IPv4Address>0.0.0.0</tt:IPv4Address></tt:Address>`+
		`<tt:Port>0</tt:Port><tt:TTL>0</tt:TTL><tt:AutoStart>false</tt:AutoStart></tt:Multicast>`+
		`<tt:SessionTimeout>PT60S</tt:SessionTimeout></%s>`,
		tag, t, t, esc(enc), p.Width, p.Height, fps, bitrate, extra, tag)
}

func audioEncXML(tag string) string {
	return fmt.Sprintf(`<%s token="audio_0"><tt:Name>audio_0</tt:Name><tt:UseCount>1</tt:UseCount>`+
		`<tt:Encoding>AAC</tt:Encoding><tt:Bitrate>64</tt:Bitrate><tt:SampleRate>16</tt:SampleRate>`+
		`<tt:Multicast><tt:Address><tt:Type>IPv4</tt:Type><tt:IPv4Address>0.0.0.0</tt:IPv4Address></tt:Address>`+
		`<tt:Port>0</tt:Port><tt:TTL>0</tt:TTL><tt:AutoStart>false</tt:AutoStart></tt:Multicast>`+
		`<tt:SessionTimeout>PT60S</tt:SessionTimeout></%s>`, tag, tag)
}

// profileXML is one media profile, as the element named tag.
func profileXML(tag string, p Profile) string {
	t := esc(p.Token)
	audioSrc, audioEnc := "", ""
	if p.HasAudio {
		audioSrc = `<tt:AudioSourceConfiguration token="audio_0"><tt:Name>audio_0</tt:Name><tt:UseCount>1</tt:UseCount><tt:SourceToken>audio_0</tt:SourceToken></tt:AudioSourceConfiguration>`
		audioEnc = audioEncXML("tt:AudioEncoderConfiguration")
	}
	ptz := ""
	if p.PanTilt || p.Zoom {
		ptz = ptzConfigurationXML("tt:PTZConfiguration", p)
	}
	return fmt.Sprintf(`<%s token="%s" fixed="true"><tt:Name>%s</tt:Name>`+
		`<tt:VideoSourceConfiguration token="%s"><tt:Name>%s</tt:Name><tt:UseCount>1</tt:UseCount>`+
		`<tt:SourceToken>%s</tt:SourceToken><tt:Bounds x="0" y="0" width="%d" height="%d"/></tt:VideoSourceConfiguration>`+
		`%s%s%s%s</%s>`,
		tag, t, esc(p.Name), t, t, t, p.Width, p.Height,
		audioSrc, videoEncXML("tt:VideoEncoderConfiguration", p), audioEnc, ptz, tag)
}

// fillHost puts the host the client reached us on into a URI whose host
// is unspecified (0.0.0.0, ::, empty), keeping its port.
func fillHost(uri, reqHost string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return uri
	}
	h := u.Hostname()
	if ip := net.ParseIP(h); h != "" && (ip == nil || !ip.IsUnspecified()) {
		return uri
	}
	host := reqHost
	if hh, _, err := net.SplitHostPort(reqHost); err == nil {
		host = hh
	}
	if p := u.Port(); p != "" {
		u.Host = net.JoinHostPort(host, p)
	} else {
		u.Host = host
	}
	return u.String()
}
