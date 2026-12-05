package zapret

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/quic-go/quic-go/http3"
)

const videoSampleBytes = 256 * 1024
const videoTestPage = "https://www.youtube.com/watch?v=M7lc1UVf-VE"

type VideoMeasurement struct {
	State  string  `json:"state"`
	Bytes  int64   `json:"bytes,omitempty"`
	Mbps   float64 `json:"mbps,omitempty"`
	Family string  `json:"family,omitempty"`
}

type YouTubeMeasurement struct {
	Video      VideoMeasurement `json:"video"`
	IPv4       string           `json:"ipv4"`
	IPv6       string           `json:"ipv6"`
	QUICTarget string           `json:"quic_target"`
	QUIC       string           `json:"quic"`
}

type VideoBenchmark struct {
	sample   *url.URL
	cdn      string
	attempts int
}

func NewVideoBenchmark(raw string) (*VideoBenchmark, error) {
	b := &VideoBenchmark{}
	if strings.TrimSpace(raw) == "" {
		return b, nil
	}
	u := parseVideoSample(strings.TrimSpace(raw))
	if u == nil {
		return nil, errors.New("нужна HTTPS-ссылка на /videoplayback с видеосервера YouTube")
	}
	b.sample, b.cdn = u, u.Hostname()
	return b, nil
}

func parseVideoSample(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		u.Port() != "" || u.Fragment != "" || u.Path != "/videoplayback" || u.RawQuery == "" {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".googlevideo.com") || !strings.EqualFold(host, u.Host) {
		return nil
	}
	return u
}

func videoBenchmarkClient(network string) (*http.Client, func()) {
	dialer := &net.Dialer{Timeout: 2500 * time.Millisecond}
	tr := &http.Transport{
		ForceAttemptHTTP2: true,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}
	return &http.Client{Transport: tr, CheckRedirect: rejectBenchmarkRedirect}, tr.CloseIdleConnections
}

func rejectBenchmarkRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (b *VideoBenchmark) discover(ctx context.Context) {
	if b.sample != nil || b.attempts >= 3 {
		return
	}
	b.attempts++
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	client, closeClient := videoBenchmarkClient("tcp")
	defer closeClient()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, videoTestPage, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept-Language", "en")
	res, err := client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 3<<20))
	if err != nil {
		return
	}
	sample, host := extractVideoSample(data)
	if host != "" {
		b.cdn = host
	}
	b.sample = sample
}

func extractVideoSample(page []byte) (*url.URL, string) {
	start := bytes.Index(page, []byte("ytInitialPlayerResponse ="))
	if start < 0 {
		return nil, ""
	}
	payload := bytes.TrimSpace(page[start+len("ytInitialPlayerResponse ="):])
	if len(payload) == 0 || payload[0] != '{' {
		return nil, ""
	}
	type format struct {
		URL      string `json:"url"`
		MIMEType string `json:"mimeType"`
	}
	var player struct {
		Streaming struct {
			Formats         []format `json:"formats"`
			AdaptiveFormats []format `json:"adaptiveFormats"`
			ServerABR       string   `json:"serverAbrStreamingUrl"`
		} `json:"streamingData"`
	}
	if err := json.NewDecoder(bytes.NewReader(payload)).Decode(&player); err != nil {
		return nil, ""
	}
	for _, f := range append(player.Streaming.Formats, player.Streaming.AdaptiveFormats...) {
		if u := parseVideoSample(f.URL); u != nil && strings.HasPrefix(f.MIMEType, "video/") {
			return u, u.Hostname()
		}
	}
	if u := parseVideoSample(player.Streaming.ServerABR); u != nil {
		return nil, u.Hostname()
	}
	return nil, ""
}

func (b *VideoBenchmark) Check(ctx context.Context) YouTubeMeasurement {
	b.discover(ctx)

	result := YouTubeMeasurement{Video: VideoMeasurement{State: "no_sample"}, IPv4: "skipped", IPv6: "skipped"}
	quicResult := make(chan string, 1)
	host := b.cdn
	result.QUICTarget = "cdn"
	if host == "" {
		host = "www.youtube.com"
		result.QUICTarget = "youtube"
	}
	go func() { quicResult <- checkHTTP3(ctx, host) }()
	if b.cdn != "" {
		type familyResult struct {
			cdn   string
			video VideoMeasurement
		}
		check := func(family string) familyResult {
			cdn := checkVideoCDN(ctx, b.cdn, family)
			video := result.Video
			if b.sample != nil && cdn != "no_address" {
				video = measureVideoSample(ctx, b.sample, family)
			}
			return familyResult{cdn, video}
		}
		v4 := make(chan familyResult, 1)
		go func() { v4 <- check("tcp4") }()
		ip6, ip4 := check("tcp6"), <-v4
		result.IPv4, result.IPv6 = ip4.cdn, ip6.cdn
		result.Video = chooseVideoMeasurement(ip4.video, ip6.video)
	}
	result.QUIC = <-quicResult
	return result
}

func checkVideoCDN(ctx context.Context, host, family string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIP(ctx, "ip"+strings.TrimPrefix(family, "tcp"), host)
	if err != nil || len(addresses) == 0 {
		return "no_address"
	}
	client, closeClient := videoBenchmarkClient(family)
	defer closeClient()
	u := url.URL{Scheme: "https", Host: host, Path: "/generate_204"}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return "no_response"
	}
	res, err := client.Do(req)
	if err != nil {
		return "no_response"
	}
	_ = res.Body.Close()
	return "reachable"
}

func measureVideoSample(ctx context.Context, sample *url.URL, family string) VideoMeasurement {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	client, closeClient := videoBenchmarkClient(family)
	defer closeClient()
	result := VideoMeasurement{State: "no_response", Family: strings.TrimPrefix(family, "tcp")}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sample.String(), nil)
	if err != nil {
		return result
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", videoSampleBytes-1))
	req.Header.Set("Accept-Encoding", "identity")
	start := time.Now()
	res, err := client.Do(req)
	if err != nil {
		return result
	}
	defer res.Body.Close()
	return readVideoSample(res, result, start)
}

func readVideoSample(res *http.Response, result VideoMeasurement, start time.Time) VideoMeasurement {
	mediaType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if (res.StatusCode != http.StatusPartialContent && res.StatusCode != http.StatusOK) || !strings.HasPrefix(mediaType, "video/") {
		result.State = "unavailable"
		return result
	}
	n, err := io.CopyN(io.Discard, res.Body, videoSampleBytes)
	result.Bytes = n
	if err != nil {
		result.State = "partial"
		return result
	}
	result.State = "ok"
	result.Mbps = float64(n*8) / time.Since(start).Seconds() / 1e6
	return result
}

func chooseVideoMeasurement(a, b VideoMeasurement) VideoMeasurement {
	if b.State == "ok" && (a.State != "ok" || b.Mbps > a.Mbps) {
		return b
	}
	if a.State == "ok" {
		return a
	}
	if b.Bytes > a.Bytes || a.State == "no_sample" {
		return b
	}
	return a
}

func checkHTTP3(ctx context.Context, host string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tr := &http3.Transport{}
	defer tr.Close()
	u := url.URL{Scheme: "https", Host: host, Path: "/generate_204"}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return "no_response"
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		return "no_response"
	}
	defer res.Body.Close()
	if res.ProtoMajor != 3 {
		return "no_response"
	}
	return "reachable"
}

func combineYouTubeMeasurements(checks []YouTubeMeasurement) *YouTubeMeasurement {
	if len(checks) == 0 {
		return nil
	}
	out := checks[len(checks)-1]
	var rates []VideoMeasurement
	for _, check := range checks {
		if check.Video.State == "ok" {
			rates = append(rates, check.Video)
		}
	}
	if len(rates) > 0 {
		sort.Slice(rates, func(i, j int) bool { return rates[i].Mbps < rates[j].Mbps })
		out.Video = rates[(len(rates)-1)/2]
	}
	return &out
}

func (m YouTubeMeasurement) reportLine() string {
	video := "образец недоступен"
	switch m.Video.State {
	case "ok":
		video = fmt.Sprintf("%.2f Мбит/с, IPv%s", m.Video.Mbps, m.Video.Family)
	case "no_response":
		video = "нет ответа"
	case "partial":
		video = fmt.Sprintf("загружено только %d байт", m.Video.Bytes)
	}
	names := map[string]string{"reachable": "есть ответ", "no_address": "нет адреса", "no_response": "нет ответа", "skipped": "не проверялся"}
	quicTarget := "сайт"
	if m.QUICTarget == "cdn" {
		quicTarget = "CDN"
	}
	return fmt.Sprintf("YouTube видео: %s · CDN IPv4: %s · CDN IPv6: %s · QUIC (%s): %s", video, names[m.IPv4], names[m.IPv6], quicTarget, names[m.QUIC])
}
