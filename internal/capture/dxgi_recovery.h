#ifndef ANYKVM_DXGI_RECOVERY_H
#define ANYKVM_DXGI_RECOVERY_H

// Access loss alone does not imply a mode change. Preserve the encoder only
// while the same attached output, geometry, rotation and physical rate remain.
static int bk_dxgi_same_output(const DXGI_OUTPUT_DESC *old, const DXGI_OUTPUT_DESC *next,
                              int old_num, int old_den, int next_num, int next_den) {
    return next->AttachedToDesktop && old->Monitor == next->Monitor &&
        old->Rotation == next->Rotation && !wcscmp(old->DeviceName, next->DeviceName) &&
        !memcmp(&old->DesktopCoordinates, &next->DesktopCoordinates, sizeof(RECT)) &&
        old_num > 0 && old_den > 0 && next_num > 0 && next_den > 0 &&
        (int64_t)old_num * next_den == (int64_t)next_num * old_den;
}

#endif
