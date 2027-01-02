package linux

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeHandOverMixer struct {
	mu       sync.Mutex
	queue    []func()
	closed   bool
	closing  chan struct{}
	wake     chan struct{}
	done     chan struct{}
	voices   []soundVoice
	pending  []soundPlayback
	accepted []soundPlayback
	ended    []uint32
	endMu    sync.Mutex
	now      func() time.Time
}

func newFakeHandOverMixer(startOK bool) *fakeHandOverMixer {
	m := &fakeHandOverMixer{
		closing: make(chan struct{}),
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
		now:     time.Now,
	}
	go func() {
		defer close(m.done)
		if !startOK {
			return
		}
		for {
			<-m.wake
			for {
				m.mu.Lock()
				if m.closed {
					m.queue = nil
					m.mu.Unlock()
					m.teardown()
					return
				}
				if len(m.queue) == 0 {
					m.mu.Unlock()
					break
				}
				fn := m.queue[0]
				m.queue = m.queue[1:]
				m.mu.Unlock()
				fn()
			}
		}
	}()
	return m
}

func (m *fakeHandOverMixer) send(fn func()) bool {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	m.queue = append(m.queue, fn)
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return true
}

func (m *fakeHandOverMixer) close() {
	m.mu.Lock()
	already := m.closed
	m.closed = true
	if !already {
		close(m.closing)
	}
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *fakeHandOverMixer) endPlayback(p soundPlayback) {
	m.endMu.Lock()
	m.ended = append(m.ended, p.playback)
	m.endMu.Unlock()
}

func (m *fakeHandOverMixer) endedPlaybacks() []uint32 {
	m.endMu.Lock()
	defer m.endMu.Unlock()
	return slices.Clone(m.ended)
}

func (m *fakeHandOverMixer) teardown() {
	for _, v := range m.voices {
		m.endPlayback(v.play)
	}
	for _, p := range m.pending {
		m.endPlayback(p)
	}
	m.voices, m.pending = nil, nil
}

func (m *fakeHandOverMixer) takeHandOver() []soundPlayback {
	now := m.now()
	var handed []soundPlayback
	for len(m.voices) > 0 {
		voice := &m.voices[0]
		wasPaused, ended := pauseSoundVoiceAt(voice, now)
		if ended {
			m.endPlayback(voice.play)
			m.voices = m.voices[1:]
			continue
		}
		handed = append(handed, handOverSoundPlayback(*voice, wasPaused))
		m.voices = m.voices[1:]
	}
	handed = append(handed, m.pending...)
	m.pending = nil
	return handed
}

func (m *fakeHandOverMixer) handOverTo(next *fakeHandOverMixer, timeout time.Duration, onTimeout func()) {
	runSoundHandOver(
		m.send,
		m.close,
		m.done,
		m.takeHandOver,
		m.endPlayback,
		next.send,
		next.closing,
		next.done,
		func(handed []soundPlayback) {
			next.pending = append(handed, next.pending...)
			next.accepted = append(next.accepted, handed...)
		},
		timeout,
		onTimeout,
	)
}

func TestPauseSoundVoiceAtAndHandOver(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 191995*soundFrameBytes)

	t.Run("playing voice deducts elapsed frames and fades", func(t *testing.T) {
		v := soundVoice{
			play: soundPlayback{
				id:             1,
				playback:       10,
				pcm:            pcm,
				rate:           1,
				fade:           24000,
				faded:          1000,
				remainingDelay: 50 * time.Millisecond, // stale delay must be cleared
			},
			started: base,
		}
		wasPaused, ended := pauseSoundVoiceAt(&v, base.Add(250*time.Millisecond))
		if wasPaused || ended {
			t.Fatalf("pauseSoundVoiceAt = (%v, %v), want (false, false)", wasPaused, ended)
		}
		gotFrames := len(v.play.pcm) / soundFrameBytes
		wantFrames := 191995 - 12000
		if gotFrames != wantFrames {
			t.Fatalf("remaining frames = %d, want %d", gotFrames, wantFrames)
		}
		if v.play.faded != 13000 {
			t.Fatalf("faded = %d, want 13000", v.play.faded)
		}
		play := handOverSoundPlayback(v, wasPaused)
		if play.paused || !play.startAt.IsZero() || play.remainingDelay != 0 {
			t.Fatalf("handOverSoundPlayback = paused:%v startAt:%v delay:%v, want false/zero/0", play.paused, play.startAt, play.remainingDelay)
		}
	})

	t.Run("playing voice scales elapsed frames by rate", func(t *testing.T) {
		v := soundVoice{
			play:    soundPlayback{id: 1, playback: 11, pcm: pcm, rate: 1.5},
			started: base,
		}
		wasPaused, ended := pauseSoundVoiceAt(&v, base.Add(200*time.Millisecond))
		if wasPaused || ended {
			t.Fatalf("pauseSoundVoiceAt = (%v, %v), want (false, false)", wasPaused, ended)
		}
		gotFrames := len(v.play.pcm) / soundFrameBytes
		wantFrames := 191995 - 14400
		if gotFrames != wantFrames {
			t.Fatalf("remaining frames = %d, want %d", gotFrames, wantFrames)
		}
	})

	t.Run("playing voice past end finishes", func(t *testing.T) {
		shortPCM := make([]byte, 4800*soundFrameBytes)
		v := soundVoice{
			play:    soundPlayback{id: 1, playback: 12, pcm: shortPCM, rate: 1},
			started: base,
		}
		wasPaused, ended := pauseSoundVoiceAt(&v, base.Add(200*time.Millisecond))
		if wasPaused || !ended {
			t.Fatalf("pauseSoundVoiceAt = (%v, %v), want (false, true)", wasPaused, ended)
		}
	})

	t.Run("future startAt preserves exact onset without cutting frames", func(t *testing.T) {
		onset := base.Add(300 * time.Millisecond)
		v := soundVoice{
			play:    soundPlayback{id: 1, playback: 13, pcm: pcm, rate: 1},
			started: onset,
		}
		wasPaused, ended := pauseSoundVoiceAt(&v, base.Add(100*time.Millisecond))
		if wasPaused || ended {
			t.Fatalf("pauseSoundVoiceAt = (%v, %v), want (false, false)", wasPaused, ended)
		}
		if len(v.play.pcm) != len(pcm) || v.remainingDelay != 200*time.Millisecond {
			t.Fatalf("len=%d delay=%v, want %d and 200ms", len(v.play.pcm), v.remainingDelay, len(pcm))
		}
		play := handOverSoundPlayback(v, wasPaused)
		if play.paused || !play.startAt.Equal(onset) || play.remainingDelay != 0 {
			t.Fatalf("handOverSoundPlayback = paused:%v startAt:%v delay:%v, want false/%v/0", play.paused, play.startAt, play.remainingDelay, onset)
		}
	})

	t.Run("paused voice preserves pcm and remainingDelay", func(t *testing.T) {
		cutPCM := pcm[9600*soundFrameBytes:]
		v := soundVoice{
			play:           soundPlayback{id: 1, playback: 14, pcm: cutPCM, rate: 1},
			paused:         true,
			remainingDelay: 125 * time.Millisecond,
		}
		wasPaused, ended := pauseSoundVoiceAt(&v, base.Add(5*time.Second))
		if !wasPaused || ended {
			t.Fatalf("pauseSoundVoiceAt = (%v, %v), want (true, false)", wasPaused, ended)
		}
		play := handOverSoundPlayback(v, wasPaused)
		if !play.paused || len(play.pcm) != len(cutPCM) || play.remainingDelay != 125*time.Millisecond || !play.startAt.IsZero() {
			t.Fatalf("unexpected paused handover: %+v", play)
		}
	})

	t.Run("looping voice advances skip inside region", func(t *testing.T) {
		loopPCM := make([]byte, 48000*soundFrameBytes)
		v := soundVoice{
			play:    soundPlayback{id: 1, playback: 15, pcm: loopPCM, rate: 1, loop: true, loopFrom: 12000, loopTo: 36000, skip: 0},
			started: base,
		}
		wasPaused, ended := pauseSoundVoiceAt(&v, base.Add(time.Second)) // 48000 frames: 0..36000 then +12000 into [12000,36000) => 24000
		if wasPaused || ended {
			t.Fatalf("pauseSoundVoiceAt = (%v, %v), want (false, false)", wasPaused, ended)
		}
		if v.play.skip != 24000 || len(v.play.pcm) != len(loopPCM) {
			t.Fatalf("skip=%d len=%d, want 24000 and %d", v.play.skip, len(v.play.pcm), len(loopPCM))
		}
	})
}

func TestSoundHandOverTransfersVoicesBeforePending(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 191995*soundFrameBytes)

	old := newFakeHandOverMixer(true)
	old.now = func() time.Time { return base.Add(200 * time.Millisecond) }
	old.voices = []soundVoice{
		{play: soundPlayback{id: 1, playback: 1, pcm: pcm, rate: 1}, started: base},
		{play: soundPlayback{id: 1, playback: 2, pcm: pcm[4800*soundFrameBytes:], rate: 1}, paused: true},
	}
	old.pending = []soundPlayback{
		{id: 1, playback: 3, pcm: pcm, rate: 1},
	}

	next := newFakeHandOverMixer(true)
	defer next.close()

	old.handOverTo(next, time.Second, func() { t.Error("unexpected handover timeout") })

	select {
	case <-old.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old mixer did not finish handover")
	}

	done := make(chan []soundPlayback, 1)
	next.send(func() { done <- slices.Clone(next.accepted) })
	got := <-done
	if len(got) != 3 {
		t.Fatalf("accepted %d playbacks, want 3", len(got))
	}
	if got[0].playback != 1 || got[1].playback != 2 || got[2].playback != 3 {
		t.Fatalf("order = [%d %d %d], want [1 2 3]", got[0].playback, got[1].playback, got[2].playback)
	}
	if frames := len(got[0].pcm) / soundFrameBytes; frames != 191995-9600 {
		t.Fatalf("playing voice frames = %d, want %d", frames, 191995-9600)
	}
	if !got[1].paused || len(got[1].pcm) != len(pcm)-4800*soundFrameBytes {
		t.Fatalf("paused voice changed unexpectedly: paused=%v len=%d", got[1].paused, len(got[1].pcm))
	}
	if ended := old.endedPlaybacks(); len(ended) != 0 {
		t.Fatalf("old ended playbacks %v during successful handover", ended)
	}
}

func TestSoundHandOverUnblocksWhenNextFailsToStart(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 48000*soundFrameBytes)

	old := newFakeHandOverMixer(true)
	old.now = func() time.Time { return base.Add(100 * time.Millisecond) }
	old.voices = []soundVoice{
		{play: soundPlayback{id: 1, playback: 10, pcm: pcm, rate: 1}, started: base},
		{play: soundPlayback{id: 1, playback: 20, pcm: pcm, rate: 1}, paused: true},
	}

	// Simulate next.run() failing gstElementSetState(PLAYING) and closing next.done
	// without ever draining its command queue.
	next := newFakeHandOverMixer(false)

	old.handOverTo(next, time.Second, nil)

	select {
	case <-old.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old mixer deadlocked when next mixer failed to start")
	}
	got := old.endedPlaybacks()
	slices.Sort(got)
	if !slices.Equal(got, []uint32{10, 20}) {
		t.Fatalf("ended playbacks = %v, want [10 20]", got)
	}
}

func TestSoundHandOverUnblocksWhenNextClosesBeforeDrain(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 48000*soundFrameBytes)

	old := newFakeHandOverMixer(true)
	old.now = func() time.Time { return base.Add(100 * time.Millisecond) }
	old.voices = []soundVoice{
		{play: soundPlayback{id: 1, playback: 30, pcm: pcm, rate: 1}, started: base},
	}

	// Simulate a hung next mixer whose OS thread never drains its queue, then
	// close() is called on it (as checkOutput or closeAudio does).
	stuck := make(chan struct{})
	defer close(stuck)
	next := &fakeHandOverMixer{
		closing: make(chan struct{}),
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go func() {
		defer close(next.done)
		<-stuck
	}()

	old.handOverTo(next, time.Second, nil)
	next.close()

	select {
	case <-old.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old mixer deadlocked when next mixer closed while stuck")
	}
	if got := old.endedPlaybacks(); !slices.Equal(got, []uint32{30}) {
		t.Fatalf("ended playbacks = %v, want [30]", got)
	}
}

func TestSoundHandOverUnblocksWhenNextRefusesSend(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 48000*soundFrameBytes)

	old := newFakeHandOverMixer(true)
	old.now = func() time.Time { return base.Add(100 * time.Millisecond) }
	old.voices = []soundVoice{
		{play: soundPlayback{id: 1, playback: 40, pcm: pcm, rate: 1}, started: base},
	}

	next := newFakeHandOverMixer(true)
	next.close()
	<-next.done

	old.handOverTo(next, time.Second, nil)

	select {
	case <-old.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old mixer deadlocked when next.send returned false")
	}
	if got := old.endedPlaybacks(); !slices.Equal(got, []uint32{40}) {
		t.Fatalf("ended playbacks = %v, want [40]", got)
	}
}

func TestSoundHandOverTimeoutEndsPlaybacksOnce(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 48000*soundFrameBytes)

	old := newFakeHandOverMixer(true)
	old.now = func() time.Time { return base.Add(100 * time.Millisecond) }
	old.voices = []soundVoice{
		{play: soundPlayback{id: 1, playback: 50, pcm: pcm, rate: 1}, started: base},
	}

	releaseOld := make(chan struct{})
	old.send(func() { <-releaseOld })

	next := newFakeHandOverMixer(true)
	defer next.close()

	var timedOut atomic.Bool
	timedOutCh := make(chan struct{})
	old.handOverTo(next, 20*time.Millisecond, func() {
		timedOut.Store(true)
		close(timedOutCh)
	})

	select {
	case <-timedOutCh:
	case <-time.After(2 * time.Second):
		t.Fatal("next mixer did not time out waiting for stuck old mixer")
	}
	close(releaseOld)

	select {
	case <-old.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old mixer did not finish after timeout")
	}
	if !timedOut.Load() {
		t.Fatal("onTimeout was not called")
	}
	if got := old.endedPlaybacks(); !slices.Equal(got, []uint32{50}) {
		t.Fatalf("ended playbacks = %v, want [50]", got)
	}
}

func TestSoundHandOverChainedReplacement(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 191995*soundFrameBytes)

	t.Run("all healthy preserves cut frames across two hops", func(t *testing.T) {
		m1 := newFakeHandOverMixer(true)
		m1.now = func() time.Time { return base.Add(150 * time.Millisecond) }
		m1.voices = []soundVoice{
			{play: soundPlayback{id: 1, playback: 60, pcm: pcm, rate: 1}, started: base},
		}
		m2 := newFakeHandOverMixer(true)
		m3 := newFakeHandOverMixer(true)
		defer m3.close()

		m1.handOverTo(m2, time.Second, func() { t.Error("m1->m2 timed out") })
		m2.handOverTo(m3, time.Second, func() { t.Error("m2->m3 timed out") })

		select {
		case <-m1.done:
		case <-time.After(2 * time.Second):
			t.Fatal("m1 did not finish")
		}
		select {
		case <-m2.done:
		case <-time.After(2 * time.Second):
			t.Fatal("m2 did not finish")
		}

		done := make(chan []soundPlayback, 1)
		m3.send(func() { done <- slices.Clone(m3.accepted) })
		got := <-done
		if len(got) != 1 || got[0].playback != 60 {
			t.Fatalf("m3 accepted = %+v, want playback 60", got)
		}
		wantFrames := 191995 - 7200
		if frames := len(got[0].pcm) / soundFrameBytes; frames != wantFrames {
			t.Fatalf("frames after chained handover = %d, want %d", frames, wantFrames)
		}
	})

	t.Run("middle mixer failing to start unblocks both ends", func(t *testing.T) {
		m1 := newFakeHandOverMixer(true)
		m1.now = func() time.Time { return base.Add(150 * time.Millisecond) }
		m1.voices = []soundVoice{
			{play: soundPlayback{id: 1, playback: 61, pcm: pcm, rate: 1}, started: base},
		}
		m2 := newFakeHandOverMixer(false)
		m3 := newFakeHandOverMixer(true)
		defer m3.close()

		m1.handOverTo(m2, time.Second, nil)
		m2.handOverTo(m3, time.Second, nil)

		select {
		case <-m1.done:
		case <-time.After(2 * time.Second):
			t.Fatal("m1 deadlocked when m2 failed to start")
		}
		synced := make(chan struct{})
		m3.send(func() { close(synced) })
		select {
		case <-synced:
		case <-time.After(2 * time.Second):
			t.Fatal("m3 did not unblock after m2 failed to start")
		}
		if got := m1.endedPlaybacks(); !slices.Equal(got, []uint32{61}) {
			t.Fatalf("m1 ended playbacks = %v, want [61]", got)
		}
	})
}

func TestSoundHandOverConcurrentCloseAccountsEveryPlaybackOnce(t *testing.T) {
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	pcm := make([]byte, 48000*soundFrameBytes)

	old := newFakeHandOverMixer(true)
	old.now = func() time.Time { return base.Add(50 * time.Millisecond) }
	old.voices = []soundVoice{
		{play: soundPlayback{id: 1, playback: 70, pcm: pcm, rate: 1}, started: base},
		{play: soundPlayback{id: 1, playback: 71, pcm: pcm, rate: 1}, paused: true},
	}
	next := newFakeHandOverMixer(true)

	old.handOverTo(next, time.Second, nil)
	next.close()

	select {
	case <-old.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old mixer did not finish during concurrent close")
	}
	select {
	case <-next.done:
	case <-time.After(2 * time.Second):
		t.Fatal("next mixer did not finish during concurrent close")
	}

	got := append(old.endedPlaybacks(), next.endedPlaybacks()...)
	slices.Sort(got)
	if !slices.Equal(got, []uint32{70, 71}) {
		t.Fatalf("total ended playbacks = %v (old=%v next=%v), want [70 71] exactly once each", got, old.endedPlaybacks(), next.endedPlaybacks())
	}
}
