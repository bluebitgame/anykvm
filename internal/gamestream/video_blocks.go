package gamestream

import (
	"anykvm/internal/videopipe"
	"context"
	"net"
)

// Send each complete FEC block immediately; overlap its UDP writes with packing
// the next block. A block needs all its data shards for parity, but later blocks
// of the picture are independent. Only one send plus one prepared block exists.
func (v *videoPacketizer) sendBlocks(ctx context.Context, conn *net.UDPConn, peer *net.UDPAddr, au []byte, key bool, timestamp uint32, size, minFEC int) (result error) {
	var sending videopipe.Flight[struct{}]
	defer func() {
		if err := sending.Close(); result == nil {
			result = err
		}
	}()
	_, err := v.packIntoBlocks(au, key, timestamp, size, minFEC, true, func(batch *packetBatch) error {
		if size >= 512 && len(au)+8 <= 212*(size-16) {
			defer batch.Release()
			return v.pacer.send(ctx, conn, peer, batch.packets)
		}
		if _, err := sending.Wait(); err != nil {
			batch.Release()
			return err
		}
		if err := ctx.Err(); err != nil {
			batch.Release()
			return err
		}
		sending.Start(func() (struct{}, error) {
			defer batch.Release()
			return struct{}{}, v.pacer.send(ctx, conn, peer, batch.packets)
		})
		return nil
	})
	return err
}
