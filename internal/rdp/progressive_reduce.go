package rdp

// MS-RDPEGFX 3.2.8.1.2.2. The first level extrapolates sample 64 as
// 2*sample63-sample62, making the final high coefficient zero. Later odd
// levels use ordinary mirroring. Sizes are 33/31, 17/16, then 9/8.
const progressiveReduceLL = 4015
