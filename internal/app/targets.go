package app

import (
	"fmt"
	"log"
	"runtime"

	"anykvm/internal/airplay"
	"anykvm/internal/ard"
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/coredevice"
	"anykvm/internal/hid"
	"anykvm/internal/logging"
	"anykvm/internal/rdp"
	"anykvm/internal/rtsp"
	"anykvm/internal/scrcpy"
	"anykvm/internal/spice"
	"anykvm/internal/vnc"
)

var targetScreenSize = capture.ScreenSize

func initialTargetSize(source string, mode capture.Mode) (int, int) {
	if mode.Width > 0 && mode.Height > 0 {
		return mode.Width, mode.Height
	}
	sourceWidth, sourceHeight := targetScreenSize(source)
	if sourceWidth > 0 && sourceHeight > 0 {
		if scaledWidth, scaledHeight, err := capture.ScaledResolution(sourceWidth, sourceHeight, mode.Scale); err == nil {
			return scaledWidth, scaledHeight
		}
	}
	// Protocol handshakes need a positive canvas even when the source is offline.
	return defaultWidth, defaultHeight
}

func buildMachines(cfg Config) []*bridge.MachineSession {
	var machines []*bridge.MachineSession

	for i, mc := range cfg.Targets {
		ms := &bridge.MachineSession{Name: mc.Name}
		if ms.Name == "" {
			ms.Name = fmt.Sprintf("Target-%d", i+1)
		}

		cw, ch, fps := capture.ParseResolution(mc.Video.Mode)
		ms.FPS = fps
		ms.CapW = cw
		ms.CapH = ch
		mode, _ := capture.ParseMode(mc.Video.Mode)
		ms.CapScale = mode.Scale
		ms.AutoResolution = capture.ResolutionFollowsClient(mc.Video.Mode) ||
			(capture.IsVirtualScreenDevice(mc.Video.Source) && mode.Width == 0 && mode.Height == 0)
		if capture.IsScreenDevice(mc.Video.Source) && !capture.IsVirtualScreenDevice(mc.Video.Source) {
			ms.AutoResolution = false // Physical screen modes remain user-managed.
		}
		ms.CursorRendering = mc.Video.CursorRendering

		dev, androidSess := newCaptureSession(cfg.namedCaptureTarget(mc))
		if err := capture.ConfigureScreenBackend(dev, mc.Video.Backend); err != nil {
			log.Printf("AnyKVM: target %q: %v", ms.Name, err)
			dev = capture.Failed(err)
		}
		if err := capture.ConfigureMode(dev, mc.Video.Mode); err != nil {
			log.Printf("AnyKVM: target %q video.mode: %v", ms.Name, err)
			dev = capture.Failed(err)
		}
		if screen, ok := dev.(capture.CursorConfigurer); ok {
			screen.SetHideCursor(mc.Video.CursorRendering != "remote")
		}
		ms.Capture = dev
		if receiver, ok := dev.(*airplay.Device); ok {
			if cfg.Web.HTTP != "" || cfg.Web.HTTPS != "" {
				receiver.EnableBrowserMedia()
			}
			ms.Activate = func() error { return receiver.StartReceiver(ms.CapW, ms.CapH, ms.FPS) }
			ms.Dispose = func() { _ = receiver.ShutdownReceiver() }
		}

		ms.FallbackW, ms.FallbackH = initialTargetSize(mc.Video.Source, mode)

		// HID.
		hidCfg := mc.HID
		if hidCfg.Device == "auto" && capture.IsScreenDevice(mc.Video.Source) {
			hidCfg.Device = "local"
		}
		spec := hid.SpecOrAuto(hidCfg.Device)
		hidType := spec.Type
		devPath := spec.Device
		profileSlot := spec.Slot
		if profileSlot < 0 {
			profileSlot = 0
		}

		mouseMode := hidCfg.MouseMode
		if mouseMode == "" {
			mouseMode = "absolute"
		}
		ms.MouseMode = mouseMode
		if pointer, ok := dev.(interface{ SetMouseMode(string) }); ok {
			pointer.SetMouseMode(mouseMode)
		}
		ms.WheelScale = mc.HID.WheelScale

		_, sourceHID := dev.(bridge.HIDSender)
		if hidCfg.Device == "" || (hidCfg.Device == "auto" && androidSess == nil && !sourceHID) {
			log.Printf("AnyKVM: target %q — HID disabled", ms.Name)
		} else if androidSess != nil {
			ms.HID = androidSess
		} else if hs, ok := dev.(bridge.HIDSender); ok {
			ms.HID = hs
			log.Printf("AnyKVM: target %q — capture-provided HID", ms.Name)
		} else if hidType == "local" {
			if h, err := hid.OpenLocal(); err == nil {
				ms.HID = h
				log.Printf("AnyKVM: target %q — local input", ms.Name)
			} else {
				log.Printf("AnyKVM: target %q — local input unavailable: %v", ms.Name, err)
			}
		} else {
			slot := hid.SlotUnset
			if hidType == "ble" || hidType == "nrf52840" {
				slot = profileSlot
			}
			ms.HID = hid.NewSessionDevice(hidType, devPath, mouseMode, slot)
			log.Printf("AnyKVM: target %q — HID ready on demand (%s/%s, mouse=%s)", ms.Name, hidType, devPath, mouseMode)
		}

		// Audio.
		if mc.Audio.Source == "auto" {
			if ad, ok := dev.(capture.AudioProvider); ok {
				ms.AudioDev = ad.AudioDevice()
			}
			if ms.AudioDev == nil && capture.IsScreenDevice(mc.Video.Source) {
				device := ""
				if runtime.GOOS == "windows" {
					device = "wasapi"
				}
				ms.AudioDev = capture.NewAudioDevice(device)
			}
		} else if mc.Audio.Source != "" {
			ms.AudioDev = capture.NewAudioDevice(mc.Audio.Source)
		}

		machines = append(machines, ms)
	}
	return machines
}

func newCaptureSession(target TargetConfig) (capture.Device, *scrcpy.Session) {
	if captureDevice := serviceCapture(target.Video.Source); captureDevice != nil {
		return captureDevice, nil
	}
	if captureDevice, ok := spice.NewCapture(target.Video.Source, target.SPICE); ok {
		return captureDevice, nil
	}
	if captureDevice, ok := rtsp.NewCapture(target.Video.Source, target.RTSP); ok {
		return captureDevice, nil
	}
	if captureDevice, ok := rdp.NewSource(target.Video.Source, target.RDP); ok {
		return captureDevice, nil
	}
	if captureDevice, ok := coredevice.NewCapture(target.Video.Source, target.HID.Device, target.CoreDevice); ok {
		return captureDevice, nil
	}
	if captureDevice, ok := ard.NewCapture(target.Video.Source, target.ARD); ok {
		return captureDevice, nil
	}
	if captureDevice, ok := airplay.NewCapture(target.Video.Source, target.AirPlay); ok {
		return captureDevice, nil
	}
	if vnc.IsVNCDevice(target.Video.Source) {
		captureDevice, err := vnc.NewVNCClient(target.Video.Source, target.VNC)
		if err != nil {
			return capture.Failed(err), nil
		}
		captureDevice.SetWakeOnLAN(target.WoL)
		logging.Infof("AnyKVM: VNC capture source configured")
		return captureDevice, nil
	}
	if !scrcpy.IsAndroidDevice(target.Video.Source) {
		return capture.NewDevice(target.Video.Source), nil
	}
	androidSession := scrcpy.NewSession(scrcpy.Options{
		Serial:                scrcpy.DeviceSerial(target.Video.Source),
		BitRate:               target.Scrcpy.BitRate,
		ServerJar:             target.Scrcpy.Server,
		Version:               target.Scrcpy.Version,
		StayAwake:             !target.Scrcpy.KeepActive,
		KeepActive:            target.Scrcpy.KeepActive,
		Audio:                 target.Audio.Source == "auto",
		Crop:                  target.Scrcpy.Crop,
		GameStreamOrientation: target.Scrcpy.GameStreamOrientation,
	})
	return scrcpy.NewCapture(androidSession), androidSession
}
