package camera

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"github.com/IDisposable/docker-wyze-bridge/internal/config"
	"github.com/IDisposable/docker-wyze-bridge/internal/go2rtcmgr"
	"github.com/IDisposable/docker-wyze-bridge/internal/wyzeapi"
)

func TestRegisterStream_RegistersSubstreamWhenConfigured(t *testing.T) {
	var mu sync.Mutex
	registered := make(map[string]string)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/streams" && r.Method == http.MethodPut {
			mu.Lock()
			registered[r.URL.Query().Get("name")] = r.URL.Query().Get("src")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	mgr, _ := newTestManager(t)
	mgr.cfg.SubstreamWidth = 1280
	cam := NewCamera(wyzeapi.CameraInfo{
		Name:  "driveway_security_cam",
		Model: "HL_CFL2",
		MAC:   "80482CAE6306",
	}, "hd", true, false)
	cam.SetForceWebRTC(true)
	mgr.cameras[cam.Name()] = cam

	client := go2rtcmgr.NewAPIClient(srv.URL, zerolog.Nop())
	mgr.registerStream(context.Background(), client, cam)

	mu.Lock()
	defer mu.Unlock()
	if _, ok := registered["driveway_security_cam"]; !ok {
		t.Fatalf("primary stream not registered: %+v", registered)
	}
	wantSub := "ffmpeg:driveway_security_cam#video=h264/sub#width=1280#audio=copy"
	if got := registered["driveway_security_cam_sub"]; got != wantSub {
		t.Errorf("substream src = %q, want %q", got, wantSub)
	}
}

func TestConfig_SubstreamWidthEnvLoading(t *testing.T) {
	t.Setenv("SUBSTREAM_WIDTH", "1280")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if cfg.SubstreamWidth != 1280 {
		t.Errorf("SubstreamWidth = %d, want 1280", cfg.SubstreamWidth)
	}
}
