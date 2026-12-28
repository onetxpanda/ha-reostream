//go:build !linux

package onvif

import (
	"context"
	"fmt"
)

type VNICCamera struct {
	Name         string
	Model        string
	MAC          string
	Backend      Backend
	LocalBackend Backend
	Events       *EventBroker
}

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

type VNICStatus struct {
	Camera   string
	Hostname string
	MAC      string
	IPv4     string
	Prefix   int
}

type VNICManager struct{}

func StartVNICs(_ context.Context, _ VNICConfig) (*VNICManager, error) {
	return nil, fmt.Errorf("onvif vnic: per_camera_macvlan is only supported on Linux")
}

func (m *VNICManager) Status() []VNICStatus { return nil }
func (m *VNICManager) Close()               {}
