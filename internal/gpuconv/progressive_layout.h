#ifndef BK_PROGRESSIVE_LAYOUT_H
#define BK_PROGRESSIVE_LAYOUT_H
#include <stddef.h>
#include <stdint.h>
#define BK_PROGRESSIVE_SEGMENTS 48u
#define BK_PROGRESSIVE_SEGMENT_BYTES 32768u
#define BK_PROGRESSIVE_INFO_BYTES (112u * 4u)
// Three dispatch records and two upgrade candidate lists stay on the GPU.
// They stay on the GPU and are reused in order by each selected pass.
static uint32_t bk_progressive_frame_plan_words(uint32_t tiles) { return tiles*4+39; }
static uint32_t bk_progressive_frame_dispatch_offset(uint32_t tiles,uint32_t stage) { return (tiles*2+3+stage*3)*4; }
static uint32_t bk_progressive_phase_dispatch_offset(uint32_t tiles,uint32_t phase,uint32_t stage) {return (tiles*2+3+phase*12+stage*3)*4;}
// The tile list grows with current-frame damage; wire packetization is separate.
static uint32_t bk_progressive_slots(const uint32_t *m) { return m[0]*6<48?48:m[0]*6; }
static uint32_t bk_progressive_entropy_bytes(const uint32_t *m) { return m[4]==2 && m[3]>=0x100?4096:32768; }
static uint32_t bk_progressive_raw_bytes(const uint32_t *m) { return m[4]==2?2048:0; }
static size_t bk_progressive_scratch_bytes(const uint32_t *m) {
    if(m[2]==0)return m[4]==2?4:(size_t)m[0]*(m[1]&1?6144:16384);
    return (size_t)(bk_progressive_slots(m)/2)*(bk_progressive_entropy_bytes(m)+bk_progressive_raw_bytes(m));
}
// Standard coefficient blocks contain four tiles and eight consecutive values.
static size_t bk_progressive_coefficient_bytes(uint32_t tiles,int tiled) {return (size_t)(tiled?(tiles+3)/4*4:tiles)*12288*4;}
static uint32_t bk_progressive_coefficient_index(uint32_t tile,uint32_t component,uint32_t i,int tiled) {return tiled?((tile/4)*12288+component*4096)*4+(tile%4)*8+(i/8)*32+i%8:tile*12288+component*4096+i;}
static uint32_t bk_progressive_cache_limit(int tiled) {return tiled?2728u:2730u;}
// FIRST/SIMPLE prepare entropy in coefficient high halves plus nonzero masks.
// Large UPGRADE jobs compact SRL events after their bounded wire segments.
static size_t bk_progressive_work_bytes(const uint32_t *m) {
    if(m[2]==0)return 4;
    size_t extra=m[4]==2?(m[0]>16?(size_t)m[0]*3*4098*4:0):
        (m[0]>=128?(size_t)m[0]*3*128*4:0);
    return bk_progressive_scratch_bytes(m)+extra;
}
// Float FIRST/SIMPLE uses half the legacy segment allocation. This keeps
// complete 4K graphs below a 128 MiB Vulkan storage-buffer range.
#define BK_PROGRESSIVE_FLOAT_SEGMENT_BYTES 16384u
static size_t bk_progressive_float_scratch_bytes(const uint32_t *m){
 return m[2]&&m[4]!=2?(size_t)(bk_progressive_slots(m)/2)*BK_PROGRESSIVE_FLOAT_SEGMENT_BYTES:bk_progressive_scratch_bytes(m);
}
static size_t bk_progressive_float_work_bytes(const uint32_t *m){
 return bk_progressive_work_bytes(m)-bk_progressive_scratch_bytes(m)+bk_progressive_float_scratch_bytes(m);
}
static size_t bk_progressive_info_bytes(const uint32_t *m) { return (size_t)(2*bk_progressive_slots(m)+16)*4; }
static int bk_progressive_validate_tiles(const uint32_t *m,size_t words,size_t input_bytes) {
    if(!m || words<16 || m[0]<1 || m[0]>16384 || words!=(m[0]>8?8+(size_t)m[0]:16) ||
        m[1]!=0 || m[2]<6 || m[2]>15 || m[4]>2 || m[5]<m[0] || m[5]>16384 ||
        (m[4] && m[5]>(128u*1024*1024)/(12288*4)) ||
        (m[4] && !((m[3]>=1 && m[3]<=4) || (m[4]==1 && m[3]==0x100) ||
                   (m[4]==2 && (m[3]==0x101 || m[3]==0x102))))) return 0;
    uint32_t limit=m[5];
    if(m[6]) {
        uint32_t width=m[6]/4;
        if(m[6]%4 || width<1 || width>8192 || m[7]<1 || m[7]>8192 ||
            (uint64_t)m[6]*m[7]>64u*1024*1024 || m[1]!=0 || m[4]==2) return 0;
        limit=((width+63)/64)*((m[7]+63)/64);
        if(m[4] && m[5]!=limit) return 0;
    }
    if(input_bytes!=(m[4]==2 || m[6]?4:(size_t)m[0]*(m[1]?6144:16384))) return 0;
    uint64_t seen[256]={0};
    for(uint32_t i=0;i<m[0];i++) {
        uint32_t index=m[8+i];
        if(index>=limit || (seen[index/64]&(1ull<<(index%64)))) return 0;
        seen[index/64]|=1ull<<(index%64);
    }
    return 1;
}
static int bk_progressive_validate(const uint32_t *m,size_t input_bytes) {
    return bk_progressive_validate_tiles(m,16,input_bytes);
}
static int bk_progressive_surface_validate(const uint32_t *p) {
    return p&&p[0]>=1&&p[0]<=8192&&p[1]>=1&&p[1]<=8192&&
        (uint64_t)p[0]*p[1]<=64u*1024*1024/4&&
        (p[3]==0||p[3]==90||p[3]==180||p[3]==270)&&
        p[4]>=1&&p[4]<=8192&&p[5]>=1&&p[5]<=8192&&
        (uint64_t)p[4]*p[5]<=64u*1024*1024/4&&
        p[8]>=1&&p[8]<=p[4]&&p[9]>=1&&p[9]<=p[5]&&
        p[6]<=p[4]-p[8]&&p[7]<=p[5]-p[9]&&p[10]<=1;
}
// Optional source hints: bit 0 adds move pairs, bit 1 adds count + sorted
// comparison Tile IDs. Raw capture rectangles are expanded only in native C.
static uint32_t bk_progressive_surface_hint_base(const uint32_t *p){return 12+((p[11]&1)?((p[4]+63)/64)*((p[5]+63)/64)*2:0);}
static int bk_progressive_surface_dirty_tile(const uint32_t *p,uint32_t i){
 if(!(p[11]&32))return 1;
 uint32_t base=bk_progressive_surface_hint_base(p),cols=(p[4]+63)/64,x=i%cols*64,y=i/cols*64;
 for(uint32_t r=0;r<p[base];r++){const uint32_t *a=p+base+1+r*4;if(x<a[2]&&y<a[3]&&x+64>a[0]&&y+64>a[1])return 1;}
 return 0;
}
static uint32_t bk_progressive_surface_comparisons(const uint32_t *p){
 uint32_t n=((p[4]+63)/64)*((p[5]+63)/64);
 if(p[10])return n;if(p[11]&32){uint32_t count=0;for(uint32_t i=0;i<n;i++)count+=bk_progressive_surface_dirty_tile(p,i);return count;}
 return (p[11]&2)?p[bk_progressive_surface_hint_base(p)]:n;
}
static int bk_progressive_surface_inplace(const uint32_t *p){
 if(!(p[11]&(2|32))||p[10]||(p[11]&16))return 0;
 if(p[11]&1)for(uint32_t i=0;i<((p[4]+63)/64)*((p[5]+63)/64);i++)if(p[12+i*2]!=UINT32_MAX)return 0;
 return 1;
}
// Explicit second sources are a tail after the existing comparison list. This
// keeps the shader-visible primary map and sparse-list offsets unchanged.
static uint32_t bk_progressive_surface_second_base(const uint32_t *p){
 uint32_t base=bk_progressive_surface_hint_base(p);return base+((p[11]&2)?1+p[base]:0)+((p[11]&32)?1+p[base]*4:0);
}
static int bk_progressive_surface_moves_validate(const uint32_t *p,size_t words) {
 if(words<12||!bk_progressive_surface_validate(p)||p[11]>63||((p[11]&32)&&(p[11]&2))||((p[11]&(4|16))&&!(p[11]&1)))return 0;
 uint32_t cols=(p[4]+63)/64,rows=(p[5]+63)/64,base=bk_progressive_surface_hint_base(p),n=cols*rows;
 if(words<base)return 0;
 uint32_t end=base;
 if(p[11]&2) {
  if(words<=base||p[base]>n)return 0;
  end=base+1+p[base];if(words<end)return 0;
  for(uint32_t i=0;i<p[base];i++)if(p[base+1+i]>=n||(i&&p[base+i]>=p[base+1+i]))return 0;
 }
 if(p[11]&32){
  if(words<=base||p[base]>16384)return 0;end=base+1+p[base]*4;if(words<end)return 0;
  for(uint32_t r=0;r<p[base];r++){const uint32_t *a=p+base+1+r*4;if(a[0]>=a[2]||a[1]>=a[3]||a[2]>p[4]||a[3]>p[5])return 0;}
 }
 if(words!=end+((p[11]&16)?n*2u:0u))return 0;
 for(uint32_t pass=0;pass<((p[11]&16)?2u:1u);pass++) {
  if(!pass&&!(p[11]&1))continue;
  uint32_t at=pass?end:12;
  for(uint32_t i=0;i<n;i++) {
   uint32_t x=p[at+2*i],y=p[at+2*i+1];
   if(x==UINT32_MAX&&y==UINT32_MAX)continue;
   if(!pass&&(p[11]&4))x&=0x7fffffffu;
   if(p[4]<64||p[5]<64||x>p[4]-64||y>p[5]-64||(i%cols)*64>p[4]-64||(i/cols)*64>p[5]-64)return 0;
  }
 }
 return 1;
}

#endif
