// Per-flight texture upload is used only by rotated/scaled Float CS input.
// Identity input keeps the storage-buffer read path and avoids this copy.
typedef struct {
  VkImage image;
  VkDeviceMemory memory;
  VkImageView view;
  uint32_t w, h;
} progressive_sampled;
static void progressive_sampled_free(bk_vk *v, progressive_sampled *s) {
  if (s->view)
    v->DestroyImageView(v->device, s->view, NULL);
  if (s->image)
    v->DestroyImage(v->device, s->image, NULL);
  if (s->memory)
    v->FreeMemory(v->device, s->memory, NULL);
  memset(s, 0, sizeof(*s));
}
static int progressive_sampled_new(bk_vk *v, progressive_sampled *s, uint32_t w,
                                   uint32_t h, char *error, size_t capacity) {
  if (s->view && s->w == w && s->h == h)
    return 0;
  progressive_sampled_free(v, s);
  VkImageCreateInfo image = {.sType = VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO,
                             .imageType = VK_IMAGE_TYPE_2D,
                             .format = VK_FORMAT_B8G8R8A8_UNORM,
                             .extent = {w, h, 1},
                             .mipLevels = 1,
                             .arrayLayers = 1,
                             .samples = VK_SAMPLE_COUNT_1_BIT,
                             .tiling = VK_IMAGE_TILING_OPTIMAL,
                             .usage = VK_IMAGE_USAGE_TRANSFER_DST_BIT |
                                      VK_IMAGE_USAGE_SAMPLED_BIT,
                             .sharingMode = VK_SHARING_MODE_EXCLUSIVE};
  TRY(v->CreateImage(v->device, &image, NULL, &s->image));
  VkMemoryRequirements requirements;
  v->GetImageMemoryRequirements(v->device, s->image, &requirements);
  uint32_t type = memory_type(v, requirements.memoryTypeBits,
                              VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT);
  if (type == UINT32_MAX)
    type = memory_type(v, requirements.memoryTypeBits, 0);
  if (type == UINT32_MAX)
    goto failed;
  VkMemoryAllocateInfo memory = {.sType =
                                     VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO,
                                 .allocationSize = requirements.size,
                                 .memoryTypeIndex = type};
  TRY(v->AllocateMemory(v->device, &memory, NULL, &s->memory));
  TRY(v->BindImageMemory(v->device, s->image, s->memory, 0));
  VkImageViewCreateInfo view = {
      .sType = VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO,
      .image = s->image,
      .viewType = VK_IMAGE_VIEW_TYPE_2D,
      .format = VK_FORMAT_B8G8R8A8_UNORM,
      .subresourceRange = {VK_IMAGE_ASPECT_COLOR_BIT, 0, 1, 0, 1}};
  TRY(v->CreateImageView(v->device, &view, NULL, &s->view));
  s->w = w;
  s->h = h;
  return 0;
failed:
  progressive_sampled_free(v, s);
  return -1;
}
static void progressive_sampled_copy(bk_vk *v, progressive_sampled *s,
                                     const bk_vk_image *source) {
  VkImageMemoryBarrier transition = {
      .sType = VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER,
      .dstAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT,
      .oldLayout = VK_IMAGE_LAYOUT_UNDEFINED,
      .newLayout = VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL,
      .srcQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED,
      .dstQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED,
      .image = s->image,
      .subresourceRange = {VK_IMAGE_ASPECT_COLOR_BIT, 0, 1, 0, 1}};
  v->CmdPipelineBarrier(v->command, VK_PIPELINE_STAGE_TOP_OF_PIPE_BIT,
                        VK_PIPELINE_STAGE_TRANSFER_BIT, 0, 0, NULL, 0, NULL, 1,
                        &transition);
  VkBufferImageCopy copy = {
      .bufferRowLength = source->pitch / 4,
      .bufferImageHeight = source->height,
      .imageSubresource = {VK_IMAGE_ASPECT_COLOR_BIT, 0, 0, 1},
      .imageExtent = {source->width, source->height, 1}};
  v->CmdCopyBufferToImage(v->command, source->output.buffer, s->image,
                          VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL, 1, &copy);
  transition.srcAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
  transition.dstAccessMask = VK_ACCESS_SHADER_READ_BIT;
  transition.oldLayout = VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL;
  transition.newLayout = VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL;
  v->CmdPipelineBarrier(v->command, VK_PIPELINE_STAGE_TRANSFER_BIT,
                        VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT, 0, 0, NULL, 0,
                        NULL, 1, &transition);
}
