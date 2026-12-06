package gpuconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Exercise the actual decoder shared by both native asynchronous backends.
// The GPU may compact a large grid to zero or one tile; lengths then use the
// compacted slot count rather than the allocation's upper bound.
func TestProgressiveFrameNativeSnapshot(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable")
	}
	root, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := `#include "progressive_frame_native.h"
#include "progressive_layout.h"
#include <vector>
#include <cassert>
int main(){
 // Every live coefficient must have one address within the four-tile cache.
 for(uint32_t n : {1u,3u,6u,9u,127u,128u,129u}) {
  size_t words=bk_progressive_coefficient_bytes(n,1)/4;std::vector<uint8_t> seen(words);
  for(uint32_t t=0;t<n;t++)for(uint32_t c=0;c<3;c++)for(uint32_t i=0;i<4096;i++) {
   uint32_t address=bk_progressive_coefficient_index(t,c,i,1);
   assert(address<words&&!seen[address]);seen[address]=1;
   assert(bk_progressive_coefficient_index(t,c,i,0)==t*12288+c*4096+i);
  }
 }

 for(uint32_t n : {1u,8u,144u})for(uint32_t active : {0u,1u})for(uint32_t budget : {8u,64u,16384u}) {
  std::vector<uint32_t> data(bk_progressive_frame_snapshot_words(n));data[n+2]=budget;
  data[n+3+n-1]=0xff123456u; // Legacy codec colors are not preprocessing flags.
  uint32_t offset=n*2+3;
  for(int i=0;i<3;i++) {
   uint32_t limit=i?(n<budget?n:budget):n,words=8+limit<16?16:8+limit,slots=limit*6<48?48:limit*6;
   data[offset]=active;data[offset+5]=n;data[offset+8]=n-1;
   data[offset+words]=active?3:0;data[offset+words+48]=active?4:0;
   offset+=words+2*slots+16;
  }
  assert(offset<=data.size());bk_progressive_frame_output o={};
  assert(bk_progressive_frame_decode(&o,data.data(),n)==0);
  assert(o.gray_first==0);
  for(int i=0;i<3;i++){auto &p=o.passes[i];assert(p.count==active&&p.bytes==active*4);if(active)assert(p.tiles[0]==n-1&&p.lengths[0]==3);}
  assert(o.passes[3].count==0&&o.passes[3].bytes==0);
  bk_progressive_frame_output_free(&o);
  auto bad=data;bad[n*2+3]=n+1;
  assert(bk_progressive_frame_decode(&o,bad.data(),n)<0);bk_progressive_frame_output_free(&o);
  // A zero budget snapshots only FIRST. Poison the omitted sections to prove
  // a recycled job cannot leak old UPGRADE lengths or payload into this frame.
  data[n+2]=0;uint32_t end=n*2+3+(8+n<16?16:8+n)+2*(n*6<48?48:n*6)+16;
  std::fill(data.begin()+end,data.end(),0xffffffffu);
  assert(bk_progressive_frame_decode(&o,data.data(),n)==0);
  assert(o.passes[0].count==active);
  for(int i=1;i<3;i++)assert(!o.passes[i].count&&!o.passes[i].bytes&&!o.passes[i].lengths);
  bk_progressive_frame_output_free(&o);
  bad=data;bad[n*2+3+(8+n<16?16:8+n)+49]=1;
  assert(bk_progressive_frame_decode(&o,bad.data(),n)<0);bk_progressive_frame_output_free(&o);
 }
 for(uint32_t n : {1u,17u,128u,129u})for(uint32_t pass : {0u,1u,2u})for(uint32_t official : {0u,1u}) {
  uint32_t words=n>8?8+n:16,slots=n*6<48?48:n*6;
  std::vector<uint32_t> data(words+slots*2+16);
  data[0]=n;data[2]=6;data[3]=pass?(official?0x100+(pass-1):2):0;data[4]=pass;data[5]=n;
  for(uint32_t i=0;i<n;i++)data[8+i]=n-1-i;
  uint32_t bytes=0;for(uint32_t i=0;i<n*6;i++){uint32_t length=i%2?(pass==2?1:0):3;data[words+i]=length;bytes+=(length+3)&~3u;}
  data[words+slots]=bytes;
  bk_progressive_frame_output o={};assert(bk_progressive_tiles_decode(&o,data.data(),words,n)==0);
  assert(o.tiles==n&&o.passes[0].count==n&&o.passes[0].bytes==bytes&&o.passes[0].tiles[0]==n-1);
  bk_progressive_frame_output_free(&o);
  auto bad=data;bad[words+slots]++;
  assert(bk_progressive_tiles_decode(&o,bad.data(),words,n)<0);bk_progressive_frame_output_free(&o);
 }

 // ICT8 snapshots validate GPU byte lengths before adapting them to borrowed
 // CPU plane descriptors. Empty frames never advertise an owned pixel pointer.
 for(uint32_t active : {0u,1u,3u}) {
  const uint32_t n=3,words=16,slots=48,at=n*2+3;
  std::vector<uint32_t> data(bk_progressive_frame_snapshot_words(n));
  data[at]=active;data[at+1]=4;data[at+5]=n;
  for(uint32_t j=0;j<active;j++){data[at+8+j]=j;data[n+3+j]=BK_PROGRESSIVE_FIRST_GRAY;data[at+words+j*6]=12288;}
  data[at+words+slots]=active*12288;
  bk_progressive_frame_output o={};assert(!bk_progressive_frame_decode_mode(&o,data.data(),n,1));
  assert(o.ict==5&&o.gray_first==active&&o.passes[0].bytes==active*12288);
  std::vector<uint8_t> pixels(active*12288);
  assert(!bk_progressive_frame_ict8_view(&o,pixels.data()));
  assert(o.passes[0].bytes==active*sizeof(bk_ict8_planes));
  if(!active)assert(!o.passes[0].packed);
  for(uint32_t j=0;j<active;j++){
   auto &v=((bk_ict8_planes*)o.passes[0].packed)[j];assert(v.rows==1);
   for(unsigned c=0;c<3;c++)assert(v.pitch[c]==4096&&v.plane[c]==pixels.data()+j*12288+c*4096);
   assert(o.passes[0].lengths[j*6]==sizeof(v));
  }
  bk_progressive_frame_output_free(&o);
  data[at+1]=3;assert(bk_progressive_frame_decode_mode(&o,data.data(),n,1)<0);bk_progressive_frame_output_free(&o);
 }
}
`
	input := filepath.Join(dir, "snapshot.cpp")
	if err := os.WriteFile(input, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "snapshot")
	if out, err := exec.Command(compiler, "-std=c++17", "-O2", "-I"+root, input, "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile snapshot: %v\n%s", err, out)
	}
	if out, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("snapshot: %v\n%s", err, out)
	}
}
