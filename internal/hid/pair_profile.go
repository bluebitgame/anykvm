package hid

import (
	"fmt"
	"time"

	"anykvm/internal/logging"
)

// PairProfile advertises and waits for a BLE target to bond.
func PairProfile(pairSpec, mouseMode string) error {
	slot, devicePath, err := ParsePairSpec(pairSpec)
	if err != nil {
		return err
	}

	device, err := OpenConfigured("ble", devicePath, mouseMode, slot)
	if err != nil {
		return fmt.Errorf("open BLE dongle: %w", err)
	}
	defer device.Close()

	ble, ok := device.BLE()
	if !ok {
		return fmt.Errorf("opened device does not support BLE profile management")
	}

	logging.Infof("AnyKVM: pairing slot %d (mouse mode: %s)...", slot, mouseMode)

	if err := ble.Pair(slot); err != nil {
		return fmt.Errorf("pair: %w", err)
	}

	logging.Infof("AnyKVM: slot %d is now advertising — pair with \"AnyKVM\" on the target device", slot)
	logging.Infof("AnyKVM: waiting for bond (USB serial may reconnect after pairing)...")

	var status ProfileStatus
	device, status, err = WaitBonded(device, devicePath, 5*time.Minute)
	if err != nil {
		return err
	}
	logging.Infof("AnyKVM: slot %d paired successfully (mode=%s)", slot, status.MouseMode)
	return nil
}
