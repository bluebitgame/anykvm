// GPU half of the frame analyzer. Backends provide bindings and entry-point
// declarations; codec adapters consume actions without reimplementing policy.
BK_FRAME_SHADER(POLICY,
#ifndef BK_FRAME_TRUSTED
#define BK_FRAME_TRUSTED(i) false
#endif
#ifndef BK_FRAME_FIRST_AUX
#define BK_FRAME_FIRST_AUX(comparison) 0u
#endif
#ifndef BK_FRAME_NONFILL_COLOR
#define BK_FRAME_NONFILL_COLOR(value) BK_COMPARE_PACK_COLOR(value)
#endif
#ifndef BK_FRAME_RECT_DAMAGE
#define BK_FRAME_RECT_DAMAGE false
#define BK_FRAME_RECT_WORD(i) 0u
#endif
#ifndef BK_FRAME_DIRTY_PARAMS
#define BK_FRAME_DIRTY_PARAMS
#define BK_FRAME_DIRTY_ARGS
#endif
bool frameDirty(uint tile,uint columns BK_FRAME_DIRTY_PARAMS) {
 if(!BK_FRAME_RECT_DAMAGE)return true;
 uint x=tile%columns*64,y=tile/columns*64;
 for(uint r=0;r<BK_FRAME_RECT_WORD(0);r++) {
  uint at=1+r*4;
  if(x<BK_FRAME_RECT_WORD(at+2)&&y<BK_FRAME_RECT_WORD(at+3)&&x+64>BK_FRAME_RECT_WORD(at)&&y+64>BK_FRAME_RECT_WORD(at+1))return true;
 }
 return false;
}
BK_FRAME_CONSTANT uint TileNone=0,TileSolidFill=1,TileCopy=2,TileFirst=3,TileUpgrade=4;
BK_FRAME_CONSTANT uint TileSelected=0x80000000u;
BK_FRAME_CONSTANT uint CopySourceIncomplete=0x01000000u,CopyPixelsDiffer=0x02000000u;
uint tileDecision(uint action,uint target){return action|(target<<8);}
uint tileRefinement(uint quality){return quality==50?tileDecision(TileUpgrade,75):quality==75?tileDecision(TileUpgrade,100):TileNone;}
uint frameDecision(uint comparison,bool moved,uint quality,uint first) {
    return (comparison&1)!=0?((comparison&2)==0?TileSolidFill:tileDecision(TileFirst,first)):
        moved?TileCopy:tileRefinement(quality);
}
)
BK_FRAME_SHADER(ANALYZE,
    uint columns=(BK_COMPARE_WIDTH+63)/64,tile=group.y*columns+group.x;
    uint n=columns*((BK_COMPARE_HEIGHT+63)/64),sx=0xffffffff,sy=0;
    bool copyIncomplete=false;
    if(BK_FRAME_HAS_DAMAGE&&BK_COMPARE_FORCE==0){tile=BK_FRAME_DAMAGE_TILE(group.x);group.x=tile%columns;group.y=tile/columns;}

#if !BK_FRAME_RECTANGLE && !BK_FRAME_FULLSCREEN
    if(!frameDirty(tile,columns BK_FRAME_DIRTY_ARGS)) {
        if(lane==0){BK_FRAME_PLAN[tile]=tileRefinement(BK_FRAME_QUALITY(tile));BK_FRAME_PLAN[n+3+tile]=0;}
        return;
    }

#endif
    if(BK_FRAME_TRUSTED(tile)) {
        // Materialized baselines still retain this capture's current pixels.
        // Retained-texture adapters make STORE a no-op and eliminate the loop.
        for(uint i=lane;i<4096;i+=BK_COMPARE_THREADS){uint x=group.x*64+i%64,y=group.y*64+i/64;
            if(x<BK_COMPARE_WIDTH&&y<BK_COMPARE_HEIGHT){BK_COMPARE_COLOR_TYPE pixel=BK_COMPARE_PIXEL(x,y);BK_COMPARE_STORE((y*BK_COMPARE_WIDTH+x)*4,pixel);}}
        if(lane==0){BK_FRAME_PLAN[tile]=TileCopy;BK_FRAME_PLAN[n+3+tile]=0x08000000u;
            if(tile==0){BK_FRAME_PLAN[n]=0;BK_FRAME_PLAN[n+1]=0;BK_FRAME_PLAN[n+2]=budget;}}
        return;
    }
    if(BK_FRAME_HAS_MOVES&&BK_COMPARE_FORCE==0) {
        sx=BK_FRAME_SOURCE_X(tile);sy=BK_FRAME_SOURCE_Y(tile);
        if(sx!=0xffffffff) {
            bool complete=true;
            for(uint y=sy/64;y<(sy+127)/64;y++)for(uint x=sx/64;x<(sx+127)/64;x++)
                complete=complete&&BK_FRAME_QUALITY(y*columns+x)==100;
            if(!complete){sx=0xffffffff;copyIncomplete=true;}
        }
    }
    ANYKVM_COMPARE_BODY
    if(lane==0) {
        if(copyIncomplete)comparison|=1;
        uint decision=frameDecision(comparison,sx!=0xffffffff,BK_FRAME_QUALITY(tile),first);
        uint wireColor=(decision&255)==TileSolidFill?BK_COMPARE_PACK_COLOR(color):BK_FRAME_NONFILL_COLOR(color);
        // Non-fill payloads may carry diagnostics; they never supply wire colors.
        if(BK_FRAME_HAS_MOVES&&BK_COMPARE_FORCE==0) {
            if((decision&255)==TileFirst&&BK_FRAME_SOURCE_X(tile)!=0xffffffff)
                wireColor=sx==0xffffffff?CopySourceIncomplete:CopyPixelsDiffer;
        }
        if((decision&255)==TileFirst)wireColor|=BK_FRAME_FIRST_AUX(comparison);
        BK_FRAME_PLAN[n+3+tile]=wireColor;
        BK_FRAME_PLAN[tile]=decision;
        if(tile==0){BK_FRAME_PLAN[n]=0;BK_FRAME_PLAN[n+1]=0;BK_FRAME_PLAN[n+2]=budget;}
    }
)
BK_FRAME_SHADER(IDLE,
    if(i>=n)return;
    BK_FRAME_PLAN[i]=tileRefinement(BK_FRAME_QUALITY(i));BK_FRAME_PLAN[n+3+i]=0;
    if(BK_FRAME_TRUSTED(i)&&frameDirty(i,(BK_COMPARE_WIDTH+63)/64 BK_FRAME_DIRTY_ARGS)){BK_FRAME_PLAN[i]=TileCopy;BK_FRAME_PLAN[n+3+i]=0x08000000u;}
    if(i==0){BK_FRAME_PLAN[n]=0;BK_FRAME_PLAN[n+1]=0;BK_FRAME_PLAN[n+2]=budget;}
)
BK_FRAME_SHADER(COLLECT,
    uint n=BK_FRAME_QUEUE_META(0,5),limit=BK_FRAME_QUEUE_META(0,0),budget=BK_FRAME_PLAN[n+2];
    uint target=BK_FRAME_QUEUE_META(0,4)==0?100:50;
    uint chunk=(n+63)/64,begin=min(lane*chunk,n),end=min(begin+chunk,n);
    uint local0=0,local1=0,local2=0;
    for(uint i=begin;i<end;i++) {
        uint a=BK_FRAME_PLAN[i];
        local0+=a==tileDecision(TileFirst,target);
        local1+=a==tileDecision(TileUpgrade,75);
        local2+=a==tileDecision(TileUpgrade,100);
    }
    queueCounts[lane]=local0;queueCounts[64+lane]=local1;queueCounts[128+lane]=local2;
    BK_FRAME_QUEUE_BARRIER;
    uint prefix0=0,prefix1=0,prefix2=0,total0=0,total1=0,total2=0;
    for(uint j=0;j<64;j++) {
        if(j<lane){prefix0+=queueCounts[j];prefix1+=queueCounts[64+j];prefix2+=queueCounts[128+j];}
        total0+=queueCounts[j];total1+=queueCounts[64+j];total2+=queueCounts[128+j];
    }
    uint scratch=n*2+39,cursor0=prefix0,cursor1=prefix1,cursor2=prefix2,pending=0;
    for(uint i=begin;i<end;i++) {
        uint a=BK_FRAME_PLAN[i],q=BK_FRAME_QUALITY(i),selected=TileNone;
        if(a==TileCopy||a==TileSolidFill){q=100;selected=a;}
        if(a==tileDecision(TileFirst,target) && cursor0<limit){BK_FRAME_QUEUE_STORE(0,8+cursor0,i);q=target;selected=a;}
        if(a==tileDecision(TileFirst,target))cursor0++;
        if(a==tileDecision(TileUpgrade,75))BK_FRAME_PLAN[scratch+cursor1++]=i;
        if(a==tileDecision(TileUpgrade,100))BK_FRAME_PLAN[scratch+n+cursor2++]=i;
        BK_FRAME_QUALITY(i)=q;BK_FRAME_PLAN[i]=selected;pending+=q==50||q==75;
    }
    queueCounts[192+lane]=pending;
    BK_FRAME_QUEUE_BARRIER;
    if(lane!=0)return;
    uint count0=min(total0,limit),count1=0,count2=0,cursor=BK_FRAME_QUALITY(n)%n;
    if(budget!=0) {
        count1=min(min(total1,BK_FRAME_QUEUE_META(1,0)),budget);
        uint lo=0,hi=total1;
        while(lo<hi){uint mid=(lo+hi)/2;if(BK_FRAME_PLAN[scratch+mid]<cursor)lo=mid+1;else hi=mid;}
        for(uint j=0;j<count1;j++) {
            uint id=BK_FRAME_PLAN[scratch+(lo+j)%total1];BK_FRAME_QUEUE_STORE(1,8+j,id);
            BK_FRAME_QUALITY(id)=75;BK_FRAME_PLAN[id]=tileDecision(TileUpgrade,75);cursor=(id+1)%n;
        }
        count2=min(min(total2,BK_FRAME_QUEUE_META(2,0)),budget-count1);lo=0;hi=total2;
        while(lo<hi){uint mid=(lo+hi)/2;if(BK_FRAME_PLAN[scratch+n+mid]<cursor)lo=mid+1;else hi=mid;}
        for(uint j=0;j<count2;j++) {
            uint id=BK_FRAME_PLAN[scratch+n+(lo+j)%total2];BK_FRAME_QUEUE_STORE(2,8+j,id);
            BK_FRAME_QUALITY(id)=100;BK_FRAME_PLAN[id]=tileDecision(TileUpgrade,100);cursor=(id+1)%n;
        }
        BK_FRAME_QUEUE_STORE(1,0,count1);BK_FRAME_QUEUE_STORE(2,0,count2);
    }
    pending=0;for(uint j=0;j<64;j++)pending+=queueCounts[192+j];
    BK_FRAME_PLAN[n]=count1+count2;BK_FRAME_PLAN[n+1]=pending-count2;BK_FRAME_QUALITY(n)=cursor;
    BK_FRAME_QUEUE_STORE(0,0,count0);
    bool raw=BK_FRAME_QUEUE_META(0,2)==0;
    if(!raw)BK_FRAME_QUEUE_STORE(0,1,(BK_FRAME_QUEUE_META(0,1)&1)|(limit>=128?2:0));
    for(uint phase=0;phase<3;phase++) {
        uint count=phase==0?count0:phase==1?count1:count2,args=n*2+3+phase*12,entropy=count;
        if(phase==0&&limit>=128)entropy=count<=8?0:count<128?min(count,(limit+63)/64):(count+63)/64;
        BK_FRAME_PLAN[args]=count;BK_FRAME_PLAN[args+1]=phase==0&&target==100&&BK_FRAME_SIMPLE_SHARED?1:3;BK_FRAME_PLAN[args+2]=1;
        BK_FRAME_PLAN[args+3]=entropy;BK_FRAME_PLAN[args+4]=3;BK_FRAME_PLAN[args+5]=1;
        BK_FRAME_PLAN[args+6]=raw?(phase!=0?1:max(1u,count)):min(count*6,1024u);
        BK_FRAME_PLAN[args+7]=raw?1:(count*6+1023)/1024;BK_FRAME_PLAN[args+8]=1;
        BK_FRAME_PLAN[args+9]=phase==0&&limit>=128&&count<=8?count:0;BK_FRAME_PLAN[args+10]=3;BK_FRAME_PLAN[args+11]=1;
        BK_FRAME_FIX_ENTROPY(phase,count,limit,args);
    }
)
