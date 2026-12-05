package zapret

import (
	"bytes"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestVideoBenchmarkRejectsUntrustedSampleURLs(t *testing.T) {
	accepted := "https://rr1.example.googlevideo.com/videoplayback?sig=example"
	for _, raw := range []string{
		"http://rr1.example.googlevideo.com/videoplayback?sig=example",
		"https://googlevideo.com.evil.example/videoplayback?sig=example",
		"https://evil.example@rr1.example.googlevideo.com/videoplayback?sig=example",
		"https://rr1.example.googlevideo.com:8443/videoplayback?sig=example",
		"https://rr1.example.googlevideo.com/another-endpoint?sig=example",
	} {
		if _, err := NewVideoBenchmark(raw); err == nil {
			t.Errorf("accepted untrusted URL %q", raw)
		}
	}
	sample, err := NewVideoBenchmark(accepted)
	if err != nil || sample.sample.String() != accepted {
		t.Fatalf("valid sample rejected: %v", err)
	}
}

func TestVideoSampleCountsMediaBytes(t *testing.T) {
	for _, test := range []struct {
		name, mediaType, want string
		code, size            int
	}{
		{"video", "video/mp4", "ok", 206, videoSampleBytes},
		{"html", "text/html", "unavailable", 200, videoSampleBytes},
		{"forbidden", "video/mp4", "unavailable", 403, videoSampleBytes},
		{"truncated video", "video/webm", "partial", 206, videoSampleBytes - 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			res := &http.Response{
				StatusCode: test.code,
				Header:     http.Header{"Content-Type": {test.mediaType}},
				Body:       io.NopCloser(bytes.NewReader(make([]byte, test.size))),
			}
			got := readVideoSample(res, VideoMeasurement{}, time.Now().Add(-time.Second))
			if got.State != test.want {
				t.Fatalf("got %+v, want %s", got, test.want)
			}
			if got.State == "ok" && (got.Bytes != videoSampleBytes || got.Mbps <= 0) {
				t.Fatalf("invalid successful measurement: %+v", got)
			}
		})
	}
}

func TestExtractVideoSampleReportsOnlyCDNForABR(t *testing.T) {
	page := []byte(`<script>var ytInitialPlayerResponse = {"streamingData":{"serverAbrStreamingUrl":"https://a.googlevideo.com/videoplayback?sig=x"}};</script>`)
	sample, host := extractVideoSample(page)
	if sample != nil || host != "a.googlevideo.com" {
		t.Fatalf("bad stream metadata: %v %q", sample, host)
	}
}
