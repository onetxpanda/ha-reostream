//go:build linux

package onvif

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

// VNICCamera describes one camera to expose on its own macvlan + netns + DHCP.
type VNICCamera struct {
	Name         string
	Model        string
	MAC          string // optional override; deterministic LAA MAC when empty
	Backend      Backend
	LocalBackend Backend // optional loopback ONVIF backend (points RTSP at local RTSP port)
	Events       *EventBroker
}

// VNICConfig configures per-camera virtual NICs.
type VNICConfig struct {
	ParentInterface    string
	ONVIFPort          int
	RTSPPort           int
	LocalONVIFBasePort int
	LocalRTSPAddr      string
	User, Pass         string
	Open               bool
	Version            string
	Discovery          bool
	DHCPClient         string
	DHCPScript         string
	Cameras            []VNICCamera
}

// VNICStatus reports the current identity and DHCP address of a virtual NIC.
type VNICStatus struct {
	Camera   string
	Hostname string
	MAC      string
	IPv4     string
	Prefix   int
}

// VNICManager owns per-camera macvlan interfaces, network namespaces, DHCP
// clients, ONVIF HTTP listeners, WS-Discovery listeners, and RTSP TCP proxies.
type VNICManager struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	nics   []*camVNIC
}

type camVNIC struct {
	camera       string
	hostname     string
	mac          string
	ns           netns.NsHandle
	nlh          *netlink.Handle
	onvifLn      net.Listener
	rtspLn       net.Listener
	httpSrv      *http.Server
	onvifSrv     *Server
	localOnvifLn net.Listener
	localHTTPSrv *http.Server

	mu     sync.RWMutex
	ipv4   string
	prefix int
}

// DeterministicMAC derives a stable Locally Administered unicast MAC address
// for a camera name so DHCP reservations stay pinned across restarts.
func DeterministicMAC(cameraName string) net.HardwareAddr {
	sum := sha256.Sum256([]byte("reostream-macvlan:" + cameraName))
	return net.HardwareAddr{0x02, 0x72, 0x65, sum[0], sum[1], sum[2]}
}

func dhcpHostname(cameraName string) string {
	var b strings.Builder
	b.WriteString("reostream-")
	for _, r := range strings.ToLower(cameraName) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	return s
}

func findParentLink(name string) (netlink.Link, error) {
	if name != "" && !strings.EqualFold(name, "auto") {
		return netlink.LinkByName(name)
	}
	routes, err := netlink.RouteList(nil, netlink.FAMILY_V4)
	if err != nil {
		return nil, fmt.Errorf("list ipv4 routes: %w", err)
	}
	for _, r := range routes {
		if r.LinkIndex <= 0 {
			continue
		}
		if r.Dst == nil || r.Dst.IP.IsUnspecified() {
			if lnk, err := netlink.LinkByIndex(r.LinkIndex); err == nil {
				return lnk, nil
			}
		}
	}
	return nil, fmt.Errorf("could not auto-detect default-route LAN interface")
}

// StartVNICs creates one isolated macvlan + netns + DHCP + ONVIF + RTSP virtual
// camera device per configured camera.
func StartVNICs(parentCtx context.Context, cfg VNICConfig) (*VNICManager, error) {
	if cfg.ONVIFPort <= 0 {
		cfg.ONVIFPort = 8000
	}
	if cfg.RTSPPort <= 0 {
		cfg.RTSPPort = 554
	}
	if cfg.DHCPClient == "" {
		cfg.DHCPClient = "udhcpc"
	}
	if cfg.DHCPScript == "" {
		cfg.DHCPScript = "/usr/local/bin/reostream-dhcp-script"
	}
	parent, err := findParentLink(cfg.ParentInterface)
	if err != nil {
		return nil, fmt.Errorf("onvif vnic: %w", err)
	}
	log.Printf("onvif-vnic: using parent LAN interface %s for %d cameras", parent.Attrs().Name, len(cfg.Cameras))

	ctx, cancel := context.WithCancel(parentCtx)
	mgr := &VNICManager{ctx: ctx, cancel: cancel}

	for idx, cam := range cfg.Cameras {
		v, err := startOneVNIC(ctx, parent, idx, cam, cfg)
		if err != nil {
			log.Printf("onvif-vnic: %s: failed to start: %v", cam.Name, err)
			continue
		}
		mgr.nics = append(mgr.nics, v)
	}
	if len(mgr.nics) == 0 && len(cfg.Cameras) > 0 {
		cancel()
		return nil, fmt.Errorf("onvif vnic: failed to initialize any camera virtual NIC")
	}
	return mgr, nil
}

func startOneVNIC(ctx context.Context, parent netlink.Link, idx int, cam VNICCamera, cfg VNICConfig) (*camVNIC, error) {
	var mac net.HardwareAddr
	if cam.MAC != "" {
		parsed, err := net.ParseMAC(cam.MAC)
		if err != nil {
			return nil, fmt.Errorf("invalid mac %q: %w", cam.MAC, err)
		}
		mac = parsed
	} else {
		mac = DeterministicMAC(cam.Name)
	}
	hostname := dhcpHostname(cam.Name)
	sum := sha256.Sum256([]byte(cam.Name))
	tmpName := fmt.Sprintf("reo_%x", sum[:4])

	// Create anonymous netns and macvlan interface on a locked OS thread.
	type setupRes struct {
		ns      netns.NsHandle
		onvifLn net.Listener
		rtspLn  net.Listener
		err     error
	}
	resCh := make(chan setupRes, 1)

	// Keep this locked OS thread alive for udhcpc so Pdeathsig never fires
	// early while udhcpc is running, and fires immediately if reostream dies.
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		origNS, err := netns.Get()
		if err != nil {
			resCh <- setupRes{err: fmt.Errorf("get host netns: %w", err)}
			return
		}
		defer origNS.Close()

		camNS, err := netns.New()
		if err != nil {
			resCh <- setupRes{err: fmt.Errorf("create netns: %w", err)}
			return
		}
		// Switch back to host netns to add the macvlan on parent NIC.
		if err := netns.Set(origNS); err != nil {
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("restore host netns: %w", err)}
			return
		}

		if old, err := netlink.LinkByName(tmpName); err == nil {
			_ = netlink.LinkDel(old)
		}
		mv := &netlink.Macvlan{
			LinkAttrs: netlink.LinkAttrs{
				Name:         tmpName,
				ParentIndex:  parent.Attrs().Index,
				HardwareAddr: mac,
			},
			Mode: netlink.MACVLAN_MODE_BRIDGE,
		}
		if err := netlink.LinkAdd(mv); err != nil {
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("add macvlan %s on %s: %w", tmpName, parent.Attrs().Name, err)}
			return
		}
		if err := netlink.LinkSetNsFd(mv, int(camNS)); err != nil {
			_ = netlink.LinkDel(mv)
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("move macvlan to netns: %w", err)}
			return
		}

		// Enter camNS to bring up lo+eth0, bind TCP listeners, and run udhcpc.
		if err := netns.Set(camNS); err != nil {
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("enter cam netns: %w", err)}
			return
		}
		if lo, err := netlink.LinkByName("lo"); err == nil {
			_ = netlink.LinkSetUp(lo)
		}
		inLink, err := netlink.LinkByName(tmpName)
		if err != nil {
			_ = netns.Set(origNS)
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("lookup %s in netns: %w", tmpName, err)}
			return
		}
		if err := netlink.LinkSetName(inLink, "eth0"); err != nil {
			_ = netns.Set(origNS)
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("rename %s to eth0: %w", tmpName, err)}
			return
		}
		if err := netlink.LinkSetUp(inLink); err != nil {
			_ = netns.Set(origNS)
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("bring eth0 up: %w", err)}
			return
		}

		onvifLn, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", cfg.ONVIFPort))
		if err != nil {
			_ = netns.Set(origNS)
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("listen onvif :%d: %w", cfg.ONVIFPort, err)}
			return
		}
		rtspLn, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", cfg.RTSPPort))
		if err != nil {
			onvifLn.Close()
			_ = netns.Set(origNS)
			camNS.Close()
			resCh <- setupRes{err: fmt.Errorf("listen rtsp :%d: %w", cfg.RTSPPort, err)}
			return
		}

		// Hand sockets and ns handle back to caller while this thread stays
		// inside camNS to supervise udhcpc.
		resCh <- setupRes{ns: camNS, onvifLn: onvifLn, rtspLn: rtspLn}

		for {
			if ctx.Err() != nil {
				break
			}
			cmd := exec.Command(cfg.DHCPClient,
				"-f",
				"-i", "eth0",
				"-x", "hostname:"+hostname,
				"-t", "5", "-T", "3", "-A", "5",
				"-s", cfg.DHCPScript,
			)
			cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
			if err := cmd.Start(); err != nil {
				log.Printf("onvif-vnic: %s: start %s: %v", cam.Name, cfg.DHCPClient, err)
				select {
				case <-ctx.Done():
					break
				case <-time.After(5 * time.Second):
					continue
				}
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-ctx.Done():
				_ = cmd.Process.Kill()
				<-done
				_ = netns.Set(origNS)
				return
			case err := <-done:
				if ctx.Err() != nil {
					_ = netns.Set(origNS)
					return
				}
				log.Printf("onvif-vnic: %s: udhcpc exited (%v), restarting", cam.Name, err)
				select {
				case <-ctx.Done():
					_ = netns.Set(origNS)
					return
				case <-time.After(3 * time.Second):
				}
			}
		}
		_ = netns.Set(origNS)
	}()

	res := <-resCh
	if res.err != nil {
		return nil, res.err
	}

	nlh, err := netlink.NewHandleAt(res.ns)
	if err != nil {
		res.onvifLn.Close()
		res.rtspLn.Close()
		res.ns.Close()
		return nil, fmt.Errorf("netlink handle in camNS: %w", err)
	}

	v := &camVNIC{
		camera:   cam.Name,
		hostname: hostname,
		mac:      strings.ToLower(mac.String()),
		ns:       res.ns,
		nlh:      nlh,
		onvifLn:  res.onvifLn,
		rtspLn:   res.rtspLn,
		prefix:   24,
	}

	model := cam.Model
	if model == "" {
		model = "Reolink " + cam.Name
	}
	o := New(cam.Backend, cfg.User, cfg.Pass, cfg.Open)
	o.Version = cfg.Version
	o.HwAddress = v.mac
	o.Model = model
	o.NetInfo = v.netInfo
	o.Events = cam.Events
	v.onvifSrv = o

	v.httpSrv = &http.Server{Handler: o.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := v.httpSrv.Serve(v.onvifLn); err != nil && err != http.ErrServerClosed {
			if ctx.Err() == nil {
				log.Printf("onvif-vnic: %s: onvif serve: %v", cam.Name, err)
			}
		}
	}()

	// Optional loopback ONVIF listener on 127.0.0.1:(base+idx) so co-located
	// Home Assistant Core can connect directly over loopback (1-hop, native
	// Baichuan motion events, no Linux macvlan host-isolation).
	if cfg.LocalONVIFBasePort > 0 && cam.LocalBackend != nil {
		lport := cfg.LocalONVIFBasePort + idx
		if lln, lerr := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", lport)); lerr == nil {
			lo := New(cam.LocalBackend, cfg.User, cfg.Pass, cfg.Open)
			lo.Version = cfg.Version
			lo.HwAddress = v.mac
			lo.Model = model
			lo.Events = cam.Events
			lo.NetInfo = func(reqHost string) (string, string, string, int) {
				return "lo", v.mac, "127.0.0.1", 8
			}
			v.localOnvifLn = lln
			v.localHTTPSrv = &http.Server{Handler: lo.Handler(), ReadHeaderTimeout: 10 * time.Second}
			go func() {
				log.Printf("onvif-vnic: %s: loopback ONVIF listening on 127.0.0.1:%d (mac=%s)", cam.Name, lport, v.mac)
				if err := v.localHTTPSrv.Serve(lln); err != nil && err != http.ErrServerClosed {
					if ctx.Err() == nil {
						log.Printf("onvif-vnic: %s: loopback onvif serve: %v", cam.Name, err)
					}
				}
			}()
		} else {
			log.Printf("onvif-vnic: %s: loopback ONVIF listen on 127.0.0.1:%d failed: %v", cam.Name, lport, lerr)
		}
	}

	// Splice RTSP TCP connections arriving on camNS :554 to local reostream RTSP.
	go v.serveRTSPProxy(ctx, cfg.LocalRTSPAddr)

	// Watch DHCP address and run WS-Discovery inside camNS once an IPv4 exists.
	go v.watchIPAndDiscovery(ctx, strconv.Itoa(cfg.ONVIFPort), cfg.Discovery)

	log.Printf("onvif-vnic: %s: virtual NIC up (mac=%s hostname=%s onvif=:%d rtsp=:%d)",
		cam.Name, v.mac, hostname, cfg.ONVIFPort, cfg.RTSPPort)
	return v, nil
}

func (v *camVNIC) readIPv4() (string, int) {
	lnk, err := v.nlh.LinkByName("eth0")
	if err != nil {
		return "", 24
	}
	addrs, err := v.nlh.AddrList(lnk, netlink.FAMILY_V4)
	if err != nil {
		return "", 24
	}
	for _, a := range addrs {
		if a.IPNet == nil {
			continue
		}
		v4 := a.IPNet.IP.To4()
		if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
			continue
		}
		ones, _ := a.IPNet.Mask.Size()
		return v4.String(), ones
	}
	return "", 24
}

func (v *camVNIC) netInfo(reqHost string) (string, string, string, int) {
	v.mu.RLock()
	ip, pfx := v.ipv4, v.prefix
	v.mu.RUnlock()
	if ip == "" {
		ip, pfx = v.readIPv4()
	}
	return "eth0", v.mac, ip, pfx
}

func (v *camVNIC) watchIPAndDiscovery(ctx context.Context, onvifPort string, discovery bool) {
	var discCancel context.CancelFunc
	defer func() {
		if discCancel != nil {
			discCancel()
		}
	}()

	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	lastIP := ""

	for {
		ip, pfx := v.readIPv4()
		if ip != "" && ip != lastIP {
			v.mu.Lock()
			v.ipv4 = ip
			v.prefix = pfx
			v.mu.Unlock()
			log.Printf("onvif-vnic: %s: DHCP lease %s/%d (mac=%s hostname=%s)",
				v.camera, ip, pfx, v.mac, v.hostname)
			lastIP = ip

			if discovery {
				if discCancel != nil {
					discCancel()
				}
				var dctx context.Context
				dctx, discCancel = context.WithCancel(ctx)
				if conn, err := v.listenDiscoveryInNS(); err != nil {
					log.Printf("onvif-vnic: %s: ws-discovery bind failed: %v", v.camera, err)
				} else {
					go v.onvifSrv.ServeDiscoveryConn(dctx, conn, onvifPort)
				}
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (v *camVNIC) listenDiscoveryInNS() (*net.UDPConn, error) {
	type res struct {
		conn *net.UDPConn
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		origNS, err := netns.Get()
		if err != nil {
			ch <- res{err: err}
			return
		}
		defer origNS.Close()
		if err := netns.Set(v.ns); err != nil {
			ch <- res{err: err}
			return
		}
		defer netns.Set(origNS)

		ifi, err := net.InterfaceByName("eth0")
		if err != nil {
			ch <- res{err: err}
			return
		}
		addr, err := net.ResolveUDPAddr("udp4", "239.255.255.250:3702")
		if err != nil {
			ch <- res{err: err}
			return
		}
		conn, err := net.ListenMulticastUDP("udp4", ifi, addr)
		ch <- res{conn: conn, err: err}
	}()
	r := <-ch
	return r.conn, r.err
}

func (v *camVNIC) serveRTSPProxy(ctx context.Context, targetAddr string) {
	for {
		c, err := v.rtspLn.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		go spliceTCP(ctx, c, targetAddr)
	}
}

func spliceTCP(ctx context.Context, client net.Conn, targetAddr string) {
	defer client.Close()
	d := net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	upstream, err := d.DialContext(ctx, "tcp4", targetAddr)
	if err != nil {
		return
	}
	defer upstream.Close()
	if tc, ok := client.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, client)
		if tc, ok := upstream.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(client, upstream)
		if tc, ok := client.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}

// Status returns the live identity and DHCP address of each camera virtual NIC.
func (m *VNICManager) Status() []VNICStatus {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]VNICStatus, 0, len(m.nics))
	for _, v := range m.nics {
		v.mu.RLock()
		out = append(out, VNICStatus{
			Camera:   v.camera,
			Hostname: v.hostname,
			MAC:      v.mac,
			IPv4:     v.ipv4,
			Prefix:   v.prefix,
		})
		v.mu.RUnlock()
	}
	return out
}

// Close shuts down all virtual NICs, DHCP clients, and listeners cleanly.
func (m *VNICManager) Close() {
	if m == nil {
		return
	}
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range m.nics {
		if v.localHTTPSrv != nil {
			_ = v.localHTTPSrv.Close()
		}
		if v.localOnvifLn != nil {
			_ = v.localOnvifLn.Close()
		}
		if v.httpSrv != nil {
			_ = v.httpSrv.Close()
		}
		if v.onvifLn != nil {
			_ = v.onvifLn.Close()
		}
		if v.rtspLn != nil {
			_ = v.rtspLn.Close()
		}
		if v.nlh != nil {
			v.nlh.Close()
		}
		_ = v.ns.Close()
	}
	m.nics = nil
}
