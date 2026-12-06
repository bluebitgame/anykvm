// Execute the production selection loop against a synthetic Vulkan inventory.
#define VK_NO_PROTOTYPES
#include "../third_party/vulkan/vulkan_core.h"
#include "../native_linux.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>
static ssize_t fixture_readlink(const char *path, char *target, size_t size) {
    (void)path; (void)target; (void)size; return -1;
}
#define readlink fixture_readlink
#include "../drm_match_linux.h"
#undef readlink

struct bk_vk {
    VkPhysicalDevice physical;
    uint32_t family, video_family, major, minor;
    PFN_vkGetPhysicalDeviceFeatures2 GetPhysicalDeviceFeatures2;
    PFN_vkGetPhysicalDeviceProperties2 GetPhysicalDeviceProperties2;
    PFN_vkGetPhysicalDeviceQueueFamilyProperties2 GetPhysicalDeviceQueueFamilyProperties2;
};
typedef struct {
    VkPhysicalDeviceType type;
    int extensions, features, compute, video;
} candidate;
static candidate candidates[3];
static candidate *get(VkPhysicalDevice d) { return &candidates[(uintptr_t)d - 1]; }
static int extensions(bk_vk *v, VkPhysicalDevice d, const char **names, uint32_t n) {
    (void)v; (void)names; (void)n; return get(d)->extensions;
}
static VKAPI_ATTR void VKAPI_CALL properties(VkPhysicalDevice d, VkPhysicalDeviceProperties2 *p) {
    p->properties.apiVersion = VK_API_VERSION_1_3;
    p->properties.deviceType = get(d)->type;
    p->properties.limits.maxPerStageDescriptorStorageBuffers = 8;
    p->properties.limits.maxDescriptorSetStorageBuffers = 8;
    VkPhysicalDeviceDrmPropertiesEXT *drm = p->pNext;
    drm->hasPrimary = VK_TRUE; drm->primaryMajor = 226; drm->primaryMinor = 0;
}
static VKAPI_ATTR void VKAPI_CALL features(VkPhysicalDevice d, VkPhysicalDeviceFeatures2 *p) {
    VkPhysicalDeviceVulkan11Features *yuv = p->pNext;
    VkPhysicalDeviceVulkan13Features *sync = yuv->pNext;
    yuv->samplerYcbcrConversion = sync->synchronization2 = get(d)->features;
    if (sync->pNext) ((VkPhysicalDeviceVideoEncodeAV1FeaturesKHR *)sync->pNext)->videoEncodeAV1 = get(d)->features;
}
static VKAPI_ATTR void VKAPI_CALL queues(VkPhysicalDevice d, uint32_t *n, VkQueueFamilyProperties2 *p) {
    *n = 1;
    if (!p) return;
    p->queueFamilyProperties.queueFlags = (get(d)->compute ? VK_QUEUE_COMPUTE_BIT : 0) |
        (get(d)->video ? VK_QUEUE_VIDEO_ENCODE_BIT_KHR : 0);
    if (p->pNext) ((VkQueueFamilyVideoPropertiesKHR *)p->pNext)->videoCodecOperations =
        VK_VIDEO_CODEC_OPERATION_ENCODE_H264_BIT_KHR | VK_VIDEO_CODEC_OPERATION_ENCODE_H265_BIT_KHR |
        VK_VIDEO_CODEC_OPERATION_ENCODE_AV1_BIT_KHR;
}
static int select_device(int mode, uint32_t n, uint32_t major, char *error, size_t capacity) {
    uint32_t minor = 0;
    bk_vk state = {0}, *v = &state;
    v->GetPhysicalDeviceFeatures2 = features;
    v->GetPhysicalDeviceProperties2 = properties;
    v->GetPhysicalDeviceQueueFamilyProperties2 = queues;
    VkPhysicalDevice devices[] = {(VkPhysicalDevice)1, (VkPhysicalDevice)2, (VkPhysicalDevice)3};
#include "video_modes.inc"
    (void)query;
#include "video_selection.inc"
    return (int)(uintptr_t)v->physical;
failed:
    return 0;
}
int main(void) {
    char error[256];
    const int hardware[] = {BK_VK_VIDEO, BK_VK_VIDEO_HEVC, BK_VK_VIDEO_AV1, BK_VK_QUERY_HEVC,
        BK_VK_QUERY_AV1, BK_VK_JPEG_DECODE, BK_VK_PROGRESSIVE};
    for (size_t m = 0; m < sizeof(hardware)/sizeof(*hardware); m++) {
        for (int unpinned = 0; unpinned <= 1; unpinned++) {
            uint32_t major = unpinned ? 0 : 226;
            candidates[0] = (candidate){VK_PHYSICAL_DEVICE_TYPE_CPU,1,1,1,1};
            assert(!select_device(hardware[m], 1, major, error, sizeof(error)));
            assert(strstr(error, "no hardware Vulkan") != NULL);
            candidates[1] = (candidate){VK_PHYSICAL_DEVICE_TYPE_INTEGRATED_GPU,1,1,1,1};
            assert(select_device(hardware[m], 2, major, error, sizeof(error)) == 2);
            candidates[1].type = VK_PHYSICAL_DEVICE_TYPE_DISCRETE_GPU;
            assert(select_device(hardware[m], 2, major, error, sizeof(error)) == 2);
            candidates[1].compute = 0;
            assert(!select_device(hardware[m], 2, major, error, sizeof(error)));
        }
    }
    // Ordinary compute keeps its existing CPU eligibility and DRM association.
    assert(select_device(BK_VK_DESKTOP, 1, 226, error, sizeof(error)) == 1);
    assert(select_device(BK_VK_JPEG, 1, 226, error, sizeof(error)) == 1);
    assert(!select_device(BK_VK_DESKTOP, 1, 227, error, sizeof(error)));
    assert(!select_device(BK_VK_VIDEO, 0, 226, error, sizeof(error)));
    candidates[0] = (candidate){VK_PHYSICAL_DEVICE_TYPE_DISCRETE_GPU,1,1,1,1};
    candidates[0].extensions = 0;
    assert(!select_device(BK_VK_VIDEO, 1, 226, error, sizeof(error)));
    candidates[0].extensions = 1; candidates[0].features = 0;
    assert(!select_device(BK_VK_VIDEO_AV1, 1, 226, error, sizeof(error)));
    candidates[0].features = 1; candidates[0].video = 0;
    assert(!select_device(BK_VK_VIDEO_HEVC, 1, 226, error, sizeof(error)));
    puts("Vulkan hardware video selection, empty inventory and independent compute policy: PASS");
    return 0;
}
