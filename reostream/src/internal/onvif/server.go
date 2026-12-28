package onvif

import (
	"context"
	"crypto/subtle"
	"encoding/xml"
	"errors"
	"html"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Profile is one camera stream as ONVIF shows it: one media profile, one video
// source and optional PTZ configuration.
type Profile struct {
	Token, Name   string
	Width, Height int
	// FPS is the stream framerate (15 when 0).
	FPS int
	// Encoding is "H264" or "H265".
	Encoding string
	// HasAudio advertises an AAC AudioEncoderConfiguration on this profile.
	HasAudio bool
	// PanTilt and Zoom offer the continuous velocity spaces (Frigate's
	// arrows and zoom buttons).
	PanTilt, Zoom bool
	// FOV offers RelativeMove in the field of view (click to move and
	// autotracking), plus relative zoom when Zoom is set.
	FOV bool
	// AbsoluteZoom offers AbsoluteMove of the zoom, 0..1.
	AbsoluteZoom bool
}

// SnapshotBackend is optionally implemented by Backend to serve fresh JPEGs
// for ONVIF GetSnapshotUri.
type SnapshotBackend interface {
	Snapshot(ctx context.Context, token string) ([]byte, error)
}

// Preset is a saved position; Token is the camera's preset id.
type Preset struct{ Token, Name string }

// Status is where a camera's PTZ is and whether it is moving.
type Status struct {
	// Pan and Tilt are -1..1, Zoom 0..1.
	Pan, Tilt, Zoom float64
	PanTiltMoving   bool
	ZoomMoving      bool
}

// Backend drives the cameras. token is always a Profile's Token; a
// method given one that names no camera returns ErrNoProfile.
type Backend interface {
	Profiles() []Profile
	StreamURI(token string) (string, error)
	// Continuous moves at a velocity, each -1..1 (+tilt is up, +zoom in),
	// until Stop.
	Continuous(ctx context.Context, token string, pan, tilt, zoom float64) error
	Stop(ctx context.Context, token string) error
	// Relative moves the centre of the view to x, y in FOV units (-1..1,
	// half the view each way, +y up) and zooms by zoom (-1..1, + in).
	Relative(ctx context.Context, token string, x, y, zoom float64) error
	// AbsoluteZoom moves the zoom to z, 0 (wide) .. 1 (tele).
	AbsoluteZoom(ctx context.Context, token string, z float64) error
	Presets(ctx context.Context, token string) ([]Preset, error)
	GotoPreset(ctx context.Context, token, preset string) error
	// SetPreset saves the current position as preset (a new one when
	// preset is "") named name, and returns its token.
	SetPreset(ctx context.Context, token, preset, name string) (string, error)
	RemovePreset(ctx context.Context, token, preset string) error
	// Status must answer from memory: Frigate polls it back to back while
	// it waits for a move to finish.
	Status(token string) (Status, error)
}

// ErrNoProfile is a token that names no camera.
var ErrNoProfile = errors.New("onvif: no such profile")

// ErrNoPreset is a preset token the camera does not have.
var ErrNoPreset = errors.New("onvif: no such preset")

// Server answers ONVIF requests.
type Server struct {
	b    Backend
	auth *authenticator

	// timers is each camera's pending ContinuousMove Timeout. A later
	// command for the camera cancels it, so the timer stops only its own
	// move.
	timersMu sync.Mutex
	timers   map[string]*time.Timer
	// Version is reported as the device's firmware version.
	Version string
	// HwAddress overrides the MAC reported by GetNetworkInterfaces.
	HwAddress string
	// Model overrides GetDeviceInformation Model ("reostream" when empty).
	Model string
	// Serial overrides GetDeviceInformation SerialNumber (MAC-derived when empty).
	Serial string
	// NetInfo optionally provides (ifName, hwAddr, ipv4, prefix) when serving
	// on a socket owned by a separate network namespace.
	NetInfo func(reqHost string) (ifName, hwAddr, ipv4 string, prefix int)
	// Events, when non-nil, enables ONVIF PullPoint event notifications.
	Events *EventBroker
}

// New serves b, checking requests against user and pass, or letting any
// request in when open.
func New(b Backend, user, pass string, open bool) *Server {
	return &Server{b: b, auth: &authenticator{user: user, pass: pass, open: open, now: time.Now}}
}

const (
	pathDevice = "/onvif/device_service"
	pathMedia  = "/onvif/media_service"
	pathPTZ    = "/onvif/ptz_service"
)

// Handler serves the three SOAP services and optional ONVIF snapshot endpoint.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+pathDevice, s.serve(s.device))
	mux.HandleFunc("POST "+pathMedia, s.serve(s.media))
	mux.HandleFunc("POST "+pathPTZ, s.serve(s.ptz))
	mux.HandleFunc("POST "+pathEvents, s.serve(s.events))
	mux.HandleFunc("GET /onvif/snapshot/{token}", s.serveSnapshot)
	return mux
}

func (s *Server) checkBasic(r *http.Request) bool {
	if s.auth.open {
		return true
	}
	u, p, ok := r.BasicAuth()
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(u), []byte(s.auth.user)) == 1 &&
		subtle.ConstantTimeCompare([]byte(p), []byte(s.auth.pass)) == 1
}

func (s *Server) serveSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.checkBasic(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="onvif"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	sb, ok := s.b.(SnapshotBackend)
	if !ok {
		http.Error(w, "Snapshots not supported", http.StatusNotFound)
		return
	}
	token, err := url.PathUnescape(r.PathValue("token"))
	if err != nil || token == "" {
		http.Error(w, "Bad token", http.StatusBadRequest)
		return
	}
	img, err := sb.Snapshot(r.Context(), token)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(img)))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(img)
}

// request is one operation to answer.
type request struct {
	w     http.ResponseWriter
	r     *http.Request
	op    string
	inner []byte
}

// decode reads the operation's element into v.
func (q *request) decode(v any) error {
	return xml.Unmarshal(q.inner, v)
}

// xaddr is the URL of a service, the way the client reached this one.
func (q *request) xaddr(path string) string {
	return "http://" + q.r.Host + path
}

// noAuth lists ONVIF PRE_AUTH operations that clients (Frigate, UniFi Protect)
// call before or during initial login negotiation.
var noAuth = map[string]bool{
	"GetSystemDateAndTime":   true,
	"GetServices":            true,
	"GetCapabilities":        true,
	"GetServiceCapabilities": true,
}

func (s *Server) serve(handle func(*request) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		env, err := readEnvelope(r.Body)
		if err != nil {
			writeFault(w, http.StatusBadRequest, "env:Sender", "", err.Error())
			return
		}
		if !noAuth[env.Op] {
			if err := s.auth.check(env.Security); err != nil && !s.checkBasic(r) {
				writeFault(w, http.StatusBadRequest, "env:Sender", faultNotAuthorized, "Sender not authorized")
				return
			}
		}
		q := &request{w: w, r: r, op: env.Op, inner: env.Inner}
		if !handle(q) {
			writeFault(w, http.StatusBadRequest, "env:Receiver", faultActionNotSupported, env.Op+" is not supported")
		}
	}
}

// fail answers err as a fault: an unknown profile or preset is the
// client's mistake, anything else the camera's.
func fail(q *request, err error) {
	switch {
	case errors.Is(err, ErrNoProfile):
		writeFault(q.w, http.StatusBadRequest, "env:Sender", faultNoProfile, "No such profile")
	case errors.Is(err, ErrNoPreset):
		writeFault(q.w, http.StatusBadRequest, "env:Sender", faultNoEntity, "No such preset")
	default:
		log.Printf("onvif: %s: %v", q.op, err)
		writeFault(q.w, http.StatusInternalServerError, "env:Receiver", "", err.Error())
	}
}

// reply answers with xmlText, already well formed.
func reply(q *request, xmlText string) {
	writeEnvelope(q.w, http.StatusOK, []byte(xmlText))
}

// esc escapes text for an element or an attribute.
func esc(s string) string { return html.EscapeString(s) }

// profileToken is the ProfileToken child most requests carry.
type profileToken struct {
	ProfileToken string `xml:"ProfileToken"`
}

func (s *Server) profile(token string) (Profile, error) {
	for _, p := range s.b.Profiles() {
		if p.Token == token {
			return p, nil
		}
	}
	return Profile{}, ErrNoProfile
}

// cancelTimeout drops token's pending ContinuousMove Timeout, if any.
func (s *Server) cancelTimeout(token string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	if t := s.timers[token]; t != nil {
		t.Stop()
		delete(s.timers, token)
	}
}

// stopAfter stops token's move after d, unless another command for it
// comes first.
func (s *Server) stopAfter(token string, d time.Duration) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	if s.timers == nil {
		s.timers = map[string]*time.Timer{}
	}
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		s.timersMu.Lock()
		if s.timers[token] != t {
			s.timersMu.Unlock()
			return
		}
		delete(s.timers, token)
		s.timersMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), moveTimeout)
		defer cancel()
		s.b.Stop(ctx, token)
	})
	s.timers[token] = t
}
