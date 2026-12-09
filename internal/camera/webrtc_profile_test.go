package camera

import (
	"strings"
	"testing"

	"github.com/IDisposable/docker-wyze-bridge/internal/config"
	"github.com/IDisposable/docker-wyze-bridge/internal/wyzeapi"
)

func TestStreamSourceFor_WebRTCProfileFragment(t *testing.T) {
	cases := []struct {
		name       string
		global     string
		camProfile *string
		wantSuffix string
		wantAbsent string
	}{
		{"unset leaves URL unchanged", "", nil, "#format=wyze", "profile="},
		{"none disables fragment", "none", nil, "#format=wyze", "profile="},
		{"global 2k appends profile", "2k", nil, "#format=wyze#profile=2k", ""},
		{"whitespace and case normalized", "  2K ", nil, "#format=wyze#profile=2k", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mgr, _ := newTestManager(t)
			mgr.cfg.WebrtcProfile = tc.global
			if tc.camProfile != nil {
				mgr.cfg.CamOverrides = map[string]config.CamOverride{
					"DRIVEWAY_SECURITY_CAM": {WebrtcProfile: tc.camProfile},
				}
			}
			cam := NewCamera(wyzeapi.CameraInfo{
				Name:  "driveway_security_cam",
				Model: "HL_CFL2",
				MAC:   "80482CAE6306",
			}, "hd", true, false)
			cam.SetForceWebRTC(true)
			mgr.cameras[cam.Name()] = cam

			u, proto := mgr.streamSourceFor(cam)
			if proto != "webrtc" {
				t.Fatalf("protocol = %q, want webrtc", proto)
			}
			if !strings.HasSuffix(u, tc.wantSuffix) {
				t.Errorf("URL = %q, want suffix %q", u, tc.wantSuffix)
			}
			if tc.wantAbsent != "" && strings.Contains(u, tc.wantAbsent) {
				t.Errorf("URL = %q, should not contain %q", u, tc.wantAbsent)
			}
		})
	}
}

func TestStreamSourceFor_WebRTCProfilePerCameraOverride(t *testing.T) {
	mgr, _ := newTestManager(t)
	mgr.cfg.WebrtcProfile = "2k"
	off := "none"
	mgr.cfg.CamOverrides = map[string]config.CamOverride{
		"GARAGE_EXTERNAL_CAM": {WebrtcProfile: &off},
	}

	garage := NewCamera(wyzeapi.CameraInfo{Name: "garage_external_cam", Model: "HL_CAM4", MAC: "80482C4A4279"}, "hd", true, false)
	garage.SetForceWebRTC(true)
	driveway := NewCamera(wyzeapi.CameraInfo{Name: "driveway_security_cam", Model: "HL_CFL2", MAC: "80482CAE6306"}, "hd", true, false)
	driveway.SetForceWebRTC(true)

	if u, _ := mgr.streamSourceFor(garage); strings.Contains(u, "profile=") {
		t.Errorf("per-camera none should suppress #profile=, got %q", u)
	}
	if u, _ := mgr.streamSourceFor(driveway); !strings.HasSuffix(u, "#format=wyze#profile=2k") {
		t.Errorf("driveway should inherit global 2k, got %q", u)
	}
}

func TestConfig_WebRTCProfileEnvLoading(t *testing.T) {
	t.Setenv("WEBRTC_PROFILE", "2k")
	t.Setenv("WEBRTC_PROFILE_GARAGE_EXTERNAL_CAM", "none")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load() failed: %v", err)
	}
	if got := cfg.CamWebrtcProfile("driveway_security_cam"); got != "2k" {
		t.Errorf("CamWebrtcProfile(driveway) = %q, want 2k", got)
	}
	if got := cfg.CamWebrtcProfile("garage_external_cam"); got != "none" {
		t.Errorf("CamWebrtcProfile(garage) = %q, want none", got)
	}
}
