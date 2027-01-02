package linux

import (
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

const (
	soundRate       = 48000
	soundFrameBytes = 2 * 4
)

type soundVoice struct {
	play           soundPlayback
	bin, src, pad  uintptr
	started, until time.Time
	// A looping voice keeps its appsrc and pushes copies of play.pcm, counted in copies, from started on; it never ends on its own.
	appsrc    uintptr
	inputRate int
	copies    int64
	// paused holds the voice suspended with its GStreamer bin removed until resumed; remainingDelay preserves a future StartAt paused before onset.
	paused         bool
	remainingDelay time.Duration
}

type soundPlayback struct {
	id, playback      uint32
	pcm               []byte
	volume, rate, pan float32
	// startAt is the Go clock time the voice should start at; zero, or a time sooner than the mixer can reach, starts it at the next mixer block.
	startAt time.Time
	loop    bool
	// loopFrom and loopTo are the frames of pcm a looping playback repeats, after a first copy from skip to loopTo.
	loopFrom, loopTo int
	// skip is how many frames of pcm the first copy of a looping playback leaves out, so that a rate change or resume continues the loop where it was.
	skip int
	// limit is the engine's playback limit, driver.MaxSoundVoices when 0.
	limit          int
	restricted     bool
	paused         bool
	remainingDelay time.Duration
	// fade is how many frames of pcm the playback's FadeIn ramps over, and faded how many of its frames played before pcm, by an earlier voice that a pause or a rate or pan change replaced.
	fade, faded int
}

// looped is where a looping playback is in pcm once it played frames from skip: on to loopTo, then around loopFrom to loopTo.
func (p soundPlayback) looped(frames int) int {
	return int(driver.AudioLoopAt(float64(p.skip+frames), float64(p.loopFrom), float64(p.loopTo)))
}

// pauseSoundVoiceAt updates voice's playback position at now for pausing or
// handing over to a replacement mixer. It reports whether the voice was already
// paused (leaving it untouched) and whether a non-looping voice had already
// played to its end.
func pauseSoundVoiceAt(voice *soundVoice, now time.Time) (wasPaused, ended bool) {
	if voice.paused {
		return true, false
	}
	if now.Before(voice.started) {
		voice.remainingDelay = voice.started.Sub(now)
		return false, false
	}
	voice.remainingDelay = 0
	elapsed := now.Sub(voice.started)
	frames := int(elapsed.Seconds() * float64(voice.play.rate) * soundRate)
	total := len(voice.play.pcm) / soundFrameBytes
	voice.play.faded = min(voice.play.faded+frames, voice.play.fade)
	if voice.play.loop {
		voice.play.skip = voice.play.looped(frames)
		return false, false
	}
	if frames >= total {
		return false, true
	}
	voice.play.pcm = voice.play.pcm[frames*soundFrameBytes:]
	return false, false
}

// handOverSoundPlayback prepares a paused voice's playback for the replacement
// mixer, preserving paused state, remaining delay, or future start time.
func handOverSoundPlayback(voice soundVoice, wasPaused bool) soundPlayback {
	play := voice.play
	play.paused, play.startAt, play.remainingDelay = wasPaused, time.Time{}, 0
	if wasPaused {
		play.remainingDelay = voice.remainingDelay
	} else if voice.remainingDelay > 0 {
		play.startAt = voice.started
	}
	return play
}

// runSoundHandOver coordinates transferring playbacks from an old mixer to a
// replacement mixer across their worker queues without deadlocking if either
// mixer fails to start, closes before draining, refuses sends, or times out.
func runSoundHandOver[T any](
	oldSend func(func()) bool,
	oldClose func(),
	oldDone <-chan struct{},
	oldTake func() []T,
	oldEnd func(T),
	nextSend func(func()) bool,
	nextClosing <-chan struct{},
	nextDone <-chan struct{},
	nextAccept func([]T),
	timeout time.Duration,
	onTimeout func(),
) {
	plays, late := make(chan []T), make(chan struct{})
	endAll := func(handed []T) {
		for _, play := range handed {
			oldEnd(play)
		}
	}
	if !oldSend(func() {
		handed := oldTake()
		select {
		case plays <- handed:
		case <-late:
			endAll(handed)
		case <-nextClosing:
			endAll(handed)
		case <-nextDone:
			endAll(handed)
		}
		oldClose() // which drops what is queued, so only now
	}) {
		oldClose()
		return
	}
	if !nextSend(func() {
		defer close(late)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case handed := <-plays:
			nextAccept(handed)
		case <-oldDone:
		case <-timer.C:
			if onTimeout != nil {
				onTimeout()
			}
		}
	}) {
		close(late)
	}
}
