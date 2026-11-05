package gpuconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFramePreprocessorNativeSnapshot(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip(err)
	}
	root, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "raw.cpp")
	text := `#include "progressive_frame_native.h"
#include <vector>
#include <cassert>
int main(){
 for(uint32_t mode:{0u,1u,2u})for(uint32_t count:{0u,1u,16u,129u})for(uint32_t budget:{0u,8u,64u,16384u}){
  if(mode==2&&budget)continue;
  uint32_t n=144,bytes=mode?6144:16384,offset=n*2+3;
  std::vector<uint32_t> data(bk_progressive_frame_snapshot_words(n));data[n+2]=budget;
  for(uint32_t stage=0;stage<(budget?3u:1u);stage++){
   uint32_t limit=stage?(n<budget?n:budget):n,words=8+limit<16?16:8+limit,maxslots=limit*6<48?48:limit*6,active=stage?(count<limit?count:limit):count,slots=active*6<48?48:active*6;
   data[offset]=active;data[offset+1]=mode;data[offset+5]=n;
   for(uint32_t i=0;i<active;i++)data[offset+8+i]=n-1-i;
   if(!stage){for(uint32_t i=0;i<count;i++)data[offset+words+i*6]=bytes;data[offset+words+slots]=count*bytes;}
   offset+=words+maxslots*2+16;
  }
  bk_progressive_frame_output output={};assert(!bk_progressive_frame_decode_mode(&output,data.data(),n,1));
  assert(output.passes[0].count==count&&output.passes[0].bytes==count*bytes);
  for(int i=1;i<3;i++)assert(!output.passes[i].bytes);
  bk_progressive_frame_output_free(&output);
  if(count){auto bad=data;bad[n*2+3+8+n]++;assert(bk_progressive_frame_decode_mode(&output,bad.data(),n,1)<0);bk_progressive_frame_output_free(&output);}
 }
}
`
	if err := os.WriteFile(source, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(dir, "raw")
	if out, err := exec.Command(compiler, "-std=c++17", "-O2", "-I"+root, source, "-o", executable).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	if out, err := exec.Command(executable).CombinedOutput(); err != nil {
		t.Fatalf("raw snapshot: %v\n%s", err, out)
	}
}
