package workbench

import (
	"encoding/binary"
	"math"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

var notificationTone = sync.OnceValue(func() []byte {
	const rate, samples = 22050, 2205
	wave := make([]byte, 44+samples*2)
	copy(wave, "RIFF")
	binary.LittleEndian.PutUint32(wave[4:], uint32(len(wave)-8))
	copy(wave[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wave[16:], 16)
	binary.LittleEndian.PutUint16(wave[20:], 1) // PCM
	binary.LittleEndian.PutUint16(wave[22:], 1) // Mono
	binary.LittleEndian.PutUint32(wave[24:], rate)
	binary.LittleEndian.PutUint32(wave[28:], rate*2)
	binary.LittleEndian.PutUint16(wave[32:], 2)
	binary.LittleEndian.PutUint16(wave[34:], 16)
	copy(wave[36:], "data")
	binary.LittleEndian.PutUint32(wave[40:], samples*2)
	for i := range samples {
		envelope := math.Sin(math.Pi * float64(i) / float64(samples))
		value := int16(4200 * envelope * math.Sin(2*math.Pi*660*float64(i)/rate))
		binary.LittleEndian.PutUint16(wave[44+2*i:], uint16(value))
	}
	return wave
})

func (w *workbench) playNotificationTone() {
	if !w.cx.Env().CanPlayAudio() {
		return
	}
	if w.notificationSound != nil {
		w.notificationSound.Play(core.SoundVoice{})
		return
	}
	if w.loadingNotificationSound {
		return
	}
	w.loadingNotificationSound = true
	w.cx.LoadSound(core.AudioSource{Data: notificationTone()}, func(sound *core.Sound, err error) {
		w.loadingNotificationSound = false
		if err == nil {
			w.notificationSound = sound
			sound.Play(core.SoundVoice{})
		}
	})
}
