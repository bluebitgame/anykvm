//go:build windows && cgo

#include "../gpuconv/progressive_windows.h"
#include "progressive_gpu_stream.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
typedef struct {
  bk_d3d_progressive *gpu;
  char *source, *surface;
  size_t source_bytes, surface_bytes;
  uint64_t adapter;
  int adapter_set, active, preprocessing, reduce, linear, transpose;
  int configured_preprocessing, configured_linear, configured_transpose, default_mrt8;
  int prior_policy;
} native_d3d;
static int native_d3d_open_device(native_d3d *p, uint64_t adapter, int set,
                                  char *error, size_t cap) {
  if (p->gpu)
    bk_d3d_progressive_free(p->gpu);
  p->gpu = NULL;
  p->adapter_set = 0;
  p->preprocessing=p->configured_preprocessing;
  p->linear=p->configured_linear;
  p->transpose=p->configured_transpose;
  p->gpu = bk_d3d_progressive_new(p->preprocessing ? NULL : p->source,
                                  p->preprocessing ? 0 : p->source_bytes,
                                  adapter, set, error, cap);
  if (!p->gpu)
    return -1;
  if(!p->preprocessing && bk_d3d_progressive_dx10(p->gpu)) {
    snprintf(error,cap,"DX10 RemoteFX supports GPU preprocessing only; pure GPU encoding requires FL11_0");
    return -1;
  }
  if(p->default_mrt8 && bk_d3d_progressive_dx10(p->gpu)) {
    p->preprocessing=2;p->linear=5;p->transpose=1;
  }
  // Native stream inputs are immutable capture snapshots or private uploads.
  bk_d3d_progressive_immutable_input(p->gpu);
  bk_d3d_progressive_prior_policy(p->gpu,p->prior_policy);
  if (p->linear && bk_d3d_progressive_dx10(p->gpu) && bk_d3d_progressive_export_linear(p->gpu,p->linear-1)) {
    snprintf(error, cap, "Tile-contiguous export requires DX10 preprocessing");
    return -1;
  }
  if(p->preprocessing==2 && bk_d3d_progressive_dx10(p->gpu) && bk_d3d_progressive_export_mrt8(p->gpu)) {
    snprintf(error,cap,"MRT8 requires DX10 preprocessing");return -1;
  }
  if(p->transpose && bk_d3d_progressive_dx10(p->gpu) && bk_d3d_progressive_export_mrt8_transposed(p->gpu)) {
    snprintf(error,cap,"Transposed MRT8 requires DX10 preprocessing");return -1;
  }
  if ((!p->preprocessing || bk_d3d_progressive_dx10(p->gpu)) &&
      bk_d3d_progressive_options(p->gpu, p->source, p->source_bytes, p->reduce,
                                 error, cap))
    return -1;
  if (bk_d3d_progressive_surface_init(p->gpu, p->surface, p->surface_bytes,
                                      error, cap)) {
    bk_d3d_progressive_free(p->gpu);
    p->gpu = NULL;
    return -1;
  }
  p->adapter = bk_d3d_progressive_adapter(p->gpu);
  p->adapter_set = 1;
  return 0;
}
static int native_d3d_submit(bk_gpu_backend *b, const bk_gpu_stream_input *in,
                             int quality, int budget, void **out, char *error,
                             size_t cap) {
  native_d3d *p = b->context;
  if (in->nv12) {
    snprintf(error, cap, "native D3D surface input requires BGRA");
    return -1;
  }
  if (!p->gpu || (in->handle && (!p->adapter_set || p->adapter != in->adapter))) {
    if (p->active)
      return BK_GPU_SUBMIT_DRAIN;
    if (!in->handle && !in->pixels) {
      snprintf(error, cap, "D3D initialization requires an input frame");
      return -1;
    }
    // Shared captures must initialize on their owning GPU. Raw CPU pixels
    // have no adapter identity and retain hardware enumeration as a fallback.
    if (native_d3d_open_device(p, in->adapter, in->handle != 0, error, cap))
      return -1;
    b->preprocessing=p->preprocessing;
    b->limit = bk_d3d_progressive_dx10(p->gpu) ? bk_d3d_progressive_tile_limit(p->gpu) : p->preprocessing ? 16384 : 2728;
  }
  if(p->preprocessing==2&&!bk_d3d_progressive_dx10(p->gpu))quality|=4u<<16;
  int result =
      in->pixels
          ? bk_d3d_frame_submit_pixels(
                p->gpu, in->pixels, in->bytes, in->parameters, in->words,
                b->quant, budget, quality, (bk_d3d_frame_job **)out, error, cap)
          : bk_d3d_frame_submit(p->gpu, in->handle, in->parameters, in->words,
                                b->quant, budget, quality,
                                (bk_d3d_frame_job **)out, error, cap);
  if (!result)
    p->active++;
  return result;
}
static int native_d3d_poll(bk_gpu_backend *b, void *job,
                           const bk_progressive_frame_output **out, char *error,
                           size_t cap) {
  native_d3d *p = b->context;
  bk_progressive_frame_output *view = NULL;
  int result = bk_d3d_frame_poll(p->gpu, job, &view, error, cap);
  *out = view;
  return result;
}
static void native_d3d_release(bk_gpu_backend *b, void *job) {
  native_d3d *p = b->context;
  bk_d3d_frame_free(p->gpu, job);
  p->active--;
}
static void native_d3d_stats(bk_gpu_backend *b, char *out, size_t cap) {
  native_d3d *p = b->context;
  if (!p->gpu) {
    snprintf(out, cap, "D3D11 device=pending-first-frame active=%d", p->active);
    return;
  }
  int dx10=bk_d3d_progressive_dx10(p->gpu),adaptive=p->linear==2||p->linear>=6;
  const char *layout=!dx10||!p->linear?"atlas":p->linear==3?"tile-contiguous-narrow":adaptive?"tile-contiguous-adaptive":"tile-contiguous";
  snprintf(out, cap, "D3D11 profile=%s pipeline=native-C-stream mode=%s active=%d layout=%s unpack=%s",dx10?"vs/ps_4_1 FL10_1":"cs_5_0 FL11_0",p->transpose?"preprocessing-mrt8-transposed":p->preprocessing==2?"preprocessing-mrt8":p->preprocessing?"preprocessing":"encoding", p->active,layout,p->transpose?"fused-vertical-workers":p->preprocessing==2?"mapped-plane-workers":"none");
  size_t schedule_used=strlen(out);
  if(schedule_used<cap)snprintf(out+schedule_used,cap-schedule_used," previous=%s",p->prior_policy==1?"off":p->prior_policy==2?"fullscreen":"culled");
  schedule_used=strlen(out);
  if(schedule_used<cap)snprintf(out+schedule_used,cap-schedule_used," schedule=%s",p->preprocessing&&dx10?"gpu-preexport":"cpu-selected");
  if(dx10&&p->preprocessing) {
    int gather=bk_d3d_progressive_metadata_gather(p->gpu);
    size_t used=strlen(out);if(used<cap)snprintf(out+used,cap-used," tile_result=ARGB-in-RGBA8 compaction=%s",gather<0?"pending":gather?"Gather-validated":"Load.r");
  }
  if (dx10 && adaptive) {
    size_t used = strlen(out);
    if (used < cap)
      snprintf(out + used, cap - used, " narrow_limit=%u", BK_DX10_BGRA_NARROW_LIMIT);
  }
  if(dx10&&p->preprocessing==2) {
    size_t used=strlen(out);if(used<cap)snprintf(out+used,cap-used," fixed_layout=%s tile_limit=%u",p->linear==3?"64x16":"512x2",bk_d3d_progressive_tile_limit(p->gpu));
  }
  if(dx10&&p->linear>=4) {
    size_t used=strlen(out);if(used<cap)snprintf(out+used,cap-used," wide_rows=2 wide_primitive=%s",p->linear==5||p->linear==7?"single-triangle":"dual-triangle");
  }
}
static void native_d3d_close(bk_gpu_backend *b) {
  native_d3d *p = b->context;
  if (p->gpu)
    bk_d3d_progressive_free(p->gpu);
  free(p->source);
  free(p->surface);
  free(p);
  free(b);
}
#if BK_DX10_WAIT_PROFILE
static void native_d3d_wait_release(bk_gpu_backend *,uint64_t *);
#endif
bk_gpu_backend *bk_gpu_backend_open(const bk_gpu_stream_config *cfg,
                                    char *error, size_t cap) {
  native_d3d *p = calloc(1, sizeof(*p));
  bk_gpu_backend *b = calloc(1, sizeof(*b));
  if (!p || !b) {
    free(p);
    free(b);
    snprintf(error, cap, "native D3D backend allocation failed");
    return NULL;
  }
  *b = (bk_gpu_backend){p,
                        cfg->preprocessing&3,
                        cfg->reduce,
                        cfg->preprocessing ? 16384 : 2728,
                        cfg->quant,
                        native_d3d_submit,
                        native_d3d_poll,
                        native_d3d_release,
                        native_d3d_stats,
                        native_d3d_close};
  p->source = malloc(cfg->source_bytes + 1);
  p->surface = malloc(cfg->surface_bytes + 1);
  if (!p->source || !p->surface) {
    native_d3d_close(b);
    snprintf(error, cap, "native D3D shader allocation failed");
    return NULL;
  }
  memcpy(p->source, cfg->source, cfg->source_bytes);
  p->source[cfg->source_bytes] = 0;
  p->source_bytes = cfg->source_bytes;
  memcpy(p->surface, cfg->surface, cfg->surface_bytes);
  p->surface[cfg->surface_bytes] = 0;
  p->surface_bytes = cfg->surface_bytes;
  p->preprocessing = cfg->preprocessing&3;
  p->transpose = !!(cfg->preprocessing&32);
  p->linear = (cfg->preprocessing&4)?((cfg->preprocessing&16)?3:(cfg->preprocessing&8)?2:1):0;
  if(cfg->preprocessing&256) p->linear=((cfg->preprocessing&8)?6:4)+!!(cfg->preprocessing&512);
  if(p->preprocessing&&!p->linear)p->linear=7;
  if(p->preprocessing==2) p->linear=5;
  p->configured_preprocessing=p->preprocessing;
  p->configured_linear=p->linear;
  p->configured_transpose=p->transpose;
  p->default_mrt8=!!(cfg->preprocessing&BK_GPU_PREPROCESS_DX10_MRT8_DEFAULT);
  p->prior_policy=(cfg->preprocessing&BK_GPU_PREPROCESS_NO_PREVIOUS)?1:(cfg->preprocessing&BK_GPU_PREPROCESS_PREVIOUS_REFERENCE)?2:0;
  p->reduce = cfg->reduce;
  // Preprocessing starts only when the capture adapter is known. Pure GPU
  // encoding keeps eager capability validation for its CPU fallback policy.
  if (!p->preprocessing && native_d3d_open_device(p, 0, 0, error, cap)) {
    native_d3d_close(b);
    return NULL;
  }
  b->preprocessing=p->preprocessing;
  if(bk_d3d_progressive_dx10(p->gpu)) {
    
    b->limit=bk_d3d_progressive_tile_limit(p->gpu);
  }
#if BK_DX10_WAIT_PROFILE
  b->wait_release=native_d3d_wait_release;
#endif
  return b;
}

#if BK_DX10_WAIT_PROFILE
static void native_d3d_wait_release(bk_gpu_backend *b,uint64_t *v) {
    native_d3d *p=b->context;bk_d3d_wait_release(p->gpu,v);
}
#endif
