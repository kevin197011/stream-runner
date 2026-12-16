// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bluenviron/gortmplib"
	"github.com/bluenviron/gortmplib/pkg/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
)

// relayOnce pulls src and republishes to dst until ctx is done or the link fails.
// Tests replace this.
var relayOnce = defaultRelayOnce

// normalizeRTMPURL maps classic rtmp://host/app/stream to gortmplib's app#stream.
// Fragment URLs are left alone. Single-segment paths stay as app-only.
func normalizeRTMPURL(u *url.URL) *url.URL {
	if u.Fragment != "" {
		return u
	}
	path := strings.Trim(u.Path, "/")
	if path == "" {
		return u
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return u
	}
	nu := *u
	nu.Path = "/" + strings.Join(parts[:len(parts)-1], "/")
	nu.RawPath = ""
	nu.Fragment = parts[len(parts)-1]
	return &nu
}

func parseRTMPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "rtmp", "rtmps":
	default:
		return nil, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("missing host")
	}
	return normalizeRTMPURL(u), nil
}

func rtmpDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{Timeout: rwTimeout}
	return d.DialContext(ctx, network, address)
}

func defaultRelayOnce(ctx context.Context, streamID, src, dst string) error {
	srcURL, err := parseRTMPURL(src)
	if err != nil {
		return fmt.Errorf("src: %w", err)
	}
	dstURL, err := parseRTMPURL(dst)
	if err != nil {
		return fmt.Errorf("dst: %w", err)
	}

	player := &gortmplib.Client{
		URL:         srcURL,
		Publish:     false,
		DialContext: rtmpDialContext,
	}
	playCtx, cancelPlay := context.WithTimeout(ctx, rwTimeout)
	err = player.Initialize(playCtx)
	cancelPlay()
	if err != nil {
		return fmt.Errorf("play connect: %w", err)
	}
	defer player.Close()

	publisher := &gortmplib.Client{
		URL:         dstURL,
		Publish:     true,
		DialContext: rtmpDialContext,
	}
	if err := waitPublishSlot(ctx); err != nil {
		return fmt.Errorf("publish slot: %w", err)
	}
	pubCtx, cancelPub := context.WithTimeout(ctx, rwTimeout)
	err = publisher.Initialize(pubCtx)
	cancelPub()
	if err != nil {
		return fmt.Errorf("publish connect: %w", err)
	}
	var (
		out         *outbound
		writer      *gortmplib.Writer
		writerReady bool
	)
	defer func() {
		publisher.Close()
		if out != nil {
			out.closeAndWait()
		}
		if writerReady {
			_ = writer.Wait()
		}
	}()

	go func() {
		<-ctx.Done()
		player.Close()
		publisher.Close()
	}()

	if err := player.NetConn().SetReadDeadline(time.Now().Add(rwTimeout)); err != nil {
		return err
	}
	reader := &gortmplib.Reader{Conn: player}
	if err := reader.Initialize(); err != nil {
		return fmt.Errorf("reader: %w", err)
	}
	if len(reader.Tracks()) == 0 {
		return fmt.Errorf("no tracks on source")
	}

	writer = &gortmplib.Writer{Conn: publisher, Tracks: reader.Tracks()}
	if err := writer.Initialize(); err != nil {
		return fmt.Errorf("writer: %w", err)
	}
	writerReady = true

	slog.Info("relaying", "stream_id", streamID, "tracks", len(reader.Tracks()))
	setStreamUp(streamID, true)

	var writeErr atomic.Pointer[error]
	pace := newPaceTracker(streamID, func() pullNet { return probePull(src) })
	pubConn := publisher.NetConn()
	fail := func(err error) {
		if err == nil {
			return
		}
		if errors.Is(err, errBitstreamFault) {
			incBitstreamFaults(streamID)
			slog.Error("bitstream fault, reconnecting", "stream_id", streamID, "error", err)
		}
		if errors.Is(err, errParamChanged) {
			slog.Error("parameter set changed, reconnecting", "stream_id", streamID, "error", err)
		}
		writeErr.CompareAndSwap(nil, &err)
		player.Close()
		publisher.Close()
	}
	writeFail := func(write func() error) error {
		_ = pubConn.SetWriteDeadline(time.Now().Add(rwTimeout))
		err := write()
		fail(err)
		return err
	}
	gate := newMediaGate(tracksNeedRAP(reader.Tracks()))
	out = newOutbound(writeFail)
	out.start()
	if err := wireTracks(streamID, reader, writer, pace, gate, out, &mediaClock{}, fail); err != nil {
		return err
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := player.NetConn().SetReadDeadline(time.Now().Add(rwTimeout)); err != nil {
			return err
		}
		if err := reader.Read(); err != nil {
			if e := writeErr.Load(); e != nil {
				return *e
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
}

func firstVideoTrack(tracks []*gortmplib.Track) *gortmplib.Track {
	for _, track := range tracks {
		if track.Codec != nil && track.Codec.IsVideo() {
			return track
		}
	}
	return nil
}

func tracksNeedRAP(tracks []*gortmplib.Track) bool {
	for _, track := range tracks {
		switch track.Codec.(type) {
		case *codecs.H264, *codecs.H265:
			return true
		}
	}
	return false
}

func wireTracks(
	streamID string,
	reader *gortmplib.Reader,
	writer *gortmplib.Writer,
	pace *paceTracker,
	gate *mediaGate,
	out *outbound,
	clock *mediaClock,
	fail func(error),
) error {
	noteGateOpen := func(wasClosed bool) {
		if wasClosed && gate.opened() {
			slog.Info("keyframe gate open", "stream_id", streamID)
		}
	}
	noteSkew := func(skew time.Duration) {
		if skew > 0 {
			slog.Warn("audio and video timestamps diverged", "stream_id", streamID, "delta", skew.String())
		}
	}
	send := func(video, key bool, pts, dts time.Duration, write func(pts, dts time.Duration) error) {
		queued, began := out.enqueue(outItem{
			video: video,
			key:   key,
			write: func() error { return write(pts, dts) },
		})
		if queued {
			return
		}
		incPublishDrops(streamID)
		if began {
			slog.Warn("publish queue full, dropping until keyframe", "stream_id", streamID)
		}
	}
	writeAudio := func(pts time.Duration, write func(pts time.Duration) error) {
		if !gate.opened() {
			return
		}
		outPTS, _, skew := clock.mapTS(false, pts, pts, time.Now())
		noteSkew(skew)
		send(false, false, outPTS, outPTS, func(outPTS, _ time.Duration) error {
			return write(outPTS)
		})
	}
	mapVideo := func(pts, dts time.Duration) (time.Duration, time.Duration) {
		outPTS, outDTS, skew := clock.mapTS(true, pts, dts, time.Now())
		noteSkew(skew)
		return outPTS, outDTS
	}
	leadVideo := firstVideoTrack(reader.Tracks())
	for _, track := range reader.Tracks() {
		switch codec := track.Codec.(type) {
		case *codecs.AV1:
			reader.OnDataAV1(track, func(pts time.Duration, tu [][]byte) {
				pace.note(pts)
				outPTS, outDTS := mapVideo(pts, pts)
				wasClosed := !gate.opened()
				_ = gate.acceptOtherVideo()
				noteGateOpen(wasClosed)
				tuCopy := cloneAU(tu)
				send(true, true, outPTS, outDTS, func(pts, _ time.Duration) error {
					return writer.WriteAV1(track, pts, tuCopy)
				})
			})
		case *codecs.VP9:
			reader.OnDataVP9(track, func(pts time.Duration, frame []byte) {
				pace.note(pts)
				outPTS, outDTS := mapVideo(pts, pts)
				wasClosed := !gate.opened()
				_ = gate.acceptOtherVideo()
				noteGateOpen(wasClosed)
				frameCopy := append([]byte(nil), frame...)
				send(true, true, outPTS, outDTS, func(pts, _ time.Duration) error {
					return writer.WriteVP9(track, pts, frameCopy)
				})
			})
		case *codecs.H265:
			reader.OnDataH265(track, func(pts, dts time.Duration, au [][]byte) {
				if h265ParamChanged(codec, au) {
					// shortcut: enhanced H265 headers have no DTS field we can set, reconnect; upgrade when gortmplib exports a timestamped header write.
					fail(errParamChanged)
					return
				}
				pace.note(pts)
				outPTS, outDTS := mapVideo(pts, dts)
				wasClosed := !gate.opened()
				ok, err := gate.acceptH265(au)
				if err != nil {
					fail(err)
					return
				}
				if !ok {
					return
				}
				noteGateOpen(wasClosed)
				auCopy := cloneAU(au)
				send(true, h265.IsRandomAccess(auCopy), outPTS, outDTS, func(pts, dts time.Duration) error {
					return writer.WriteH265(track, pts, dts, auCopy)
				})
			})
		case *codecs.H264:
			reader.OnDataH264(track, func(pts, dts time.Duration, au [][]byte) {
				pace.note(pts)
				outPTS, outDTS := mapVideo(pts, dts)
				sps, pps, changed := nextH264Params(codec, au)
				if changed {
					if track != leadVideo {
						fail(fmt.Errorf("parameter set changed on a secondary video track"))
						return
					}
					if err := queueH264Header(out, codec, writer.Conn, sps, pps, outDTS); err != nil {
						fail(err)
						return
					}
					slog.Info("sequence header updated", "stream_id", streamID, "codec", "h264")
				}
				wasClosed := !gate.opened()
				ok, err := gate.acceptH264(au)
				if err != nil {
					fail(err)
					return
				}
				if !ok {
					return
				}
				noteGateOpen(wasClosed)
				auCopy := cloneAU(au)
				send(true, h264.IsRandomAccess(auCopy), outPTS, outDTS, func(pts, dts time.Duration) error {
					return writer.WriteH264(track, pts, dts, auCopy)
				})
			})
		case *codecs.Opus:
			reader.OnDataOpus(track, func(pts time.Duration, packet []byte) {
				packetCopy := append([]byte(nil), packet...)
				writeAudio(pts, func(pts time.Duration) error { return writer.WriteOpus(track, pts, packetCopy) })
			})
		case *codecs.FLAC:
			reader.OnDataFLAC(track, func(pts time.Duration, frame []byte) {
				frameCopy := append([]byte(nil), frame...)
				writeAudio(pts, func(pts time.Duration) error { return writer.WriteFLAC(track, pts, frameCopy) })
			})
		case *codecs.MPEG4Audio:
			reader.OnDataMPEG4Audio(track, func(pts time.Duration, au []byte) {
				auCopy := append([]byte(nil), au...)
				writeAudio(pts, func(pts time.Duration) error { return writer.WriteMPEG4Audio(track, pts, auCopy) })
			})
		case *codecs.MPEG1Audio:
			reader.OnDataMPEG1Audio(track, func(pts time.Duration, frame []byte) {
				frameCopy := append([]byte(nil), frame...)
				writeAudio(pts, func(pts time.Duration) error { return writer.WriteMPEG1Audio(track, pts, frameCopy) })
			})
		case *codecs.AC3:
			reader.OnDataAC3(track, func(pts time.Duration, frame []byte) {
				frameCopy := append([]byte(nil), frame...)
				writeAudio(pts, func(pts time.Duration) error { return writer.WriteAC3(track, pts, frameCopy) })
			})
		case *codecs.G711:
			reader.OnDataG711(track, func(pts time.Duration, samples []byte) {
				samplesCopy := append([]byte(nil), samples...)
				writeAudio(pts, func(pts time.Duration) error { return writer.WriteG711(track, pts, samplesCopy) })
			})
		case *codecs.LPCM:
			reader.OnDataLPCM(track, func(pts time.Duration, samples []byte) {
				samplesCopy := append([]byte(nil), samples...)
				writeAudio(pts, func(pts time.Duration) error { return writer.WriteLPCM(track, pts, samplesCopy) })
			})
		default:
			return fmt.Errorf("unsupported codec %T", track.Codec)
		}
	}
	return nil
}

func queueH264Header(out *outbound, codec *codecs.H264, conn gortmplib.Conn, sps, pps []byte, dts time.Duration) error {
	spsCopy := append([]byte(nil), sps...)
	ppsCopy := append([]byte(nil), pps...)
	queued, _ := out.enqueue(outItem{
		header: true,
		write: func() error {
			return writeH264Sequence(conn, spsCopy, ppsCopy, dts)
		},
	})
	if !queued {
		return errPublishStalled
	}
	codec.SPS = spsCopy
	codec.PPS = ppsCopy
	return nil
}
