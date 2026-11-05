#import <CoreGraphics/CoreGraphics.h>
static CFArrayRef fixture_window_info(CGWindowListOption option, CGWindowID relative);
static CGRect fixture_display_bounds(CGDirectDisplayID display);
#define CGWindowListCopyWindowInfo fixture_window_info
#define CGDisplayBounds fixture_display_bounds
#include "../screen_darwin.m"
#undef CGWindowListCopyWindowInfo
#undef CGDisplayBounds
#include <assert.h>

static NSArray *windowList;
static CGRect displayBounds;
static NSLock *captureLock;
static int queries;
static BOOL dictionaryRects,asyncQueries;
static dispatch_semaphore_t queryGate,queryEntered;
static CFArrayRef fixture_window_info(CGWindowListOption option, CGWindowID relative) {
    assert(option == (kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements));
    assert(relative == kCGNullWindowID);
    // The asynchronous case proves lock independence by taking live captures
    // while this query is blocked; another capture may legitimately own it here.
    if(!asyncQueries){assert([captureLock tryLock]);[captureLock unlock];}
    queries++;
    if(queryGate){dispatch_semaphore_signal(queryEntered);dispatch_semaphore_wait(queryGate,DISPATCH_TIME_FOREVER);}
    return (CFArrayRef)[windowList retain];
}
static CGRect fixture_display_bounds(CGDirectDisplayID display) {
    assert(display == 123);
    return displayBounds;
}
static NSDictionary *window(int number, int owner, CGRect bounds) {
    return @{(id)kCGWindowNumber: @(number), (id)kCGWindowOwnerPID: @(owner),
        (id)kCGWindowBounds: [(id)CGRectCreateDictionaryRepresentation(bounds) autorelease],
        (id)kCGWindowLayer: @0, (id)kCGWindowAlpha: @1, (id)kCGWindowIsOnscreen: @YES};
}
static id dirty_rect(CGRect rect) {
    return dictionaryRects ? [(id)CGRectCreateDictionaryRepresentation(rect) autorelease]
                           : [NSValue valueWithRect:rect];
}
static NSMutableDictionary *metadata(void) {
    return [@{SCStreamFrameInfoStatus: @(SCFrameStatusComplete),
        SCStreamFrameInfoScaleFactor: @2, SCStreamFrameInfoContentScale: @1,
        SCStreamFrameInfoContentRect: [(id)CGRectCreateDictionaryRepresentation(CGRectMake(0,0,192,128)) autorelease],
        SCStreamFrameInfoDirtyRects: @[dirty_rect(CGRectMake(1,1,1,1))]} mutableCopy];
}
static void deliver(BKScreen *s, CVPixelBufferRef pixel, NSDictionary *info) {
    // Geometry tests consume a completed advisory snapshot. Scheduling itself
    // is exercised below with a deliberately blocked WindowServer query.
    if(!asyncQueries){
        if([info[SCStreamFrameInfoStatus] intValue]==SCFrameStatusComplete&&s->damageEnabled&&s->windowMovesEnabled&&s->damageDisplay&&
            (!s->windowSnapshot||bk_screen_has_dirty_rects(info[SCStreamFrameInfoDirtyRects]))){
            [s requestWindowSnapshot];dispatch_sync(s->windowQueue,^{});
        }
        s->windowQueryPending=YES;
    }
    CMVideoFormatDescriptionRef format = NULL;
    assert(!CMVideoFormatDescriptionCreateForImageBuffer(NULL, pixel, &format));
    CMSampleTimingInfo timing = {kCMTimeInvalid, kCMTimeZero, kCMTimeInvalid};
    CMSampleBufferRef sample = NULL;
    assert(!CMSampleBufferCreateReadyWithImageBuffer(NULL, pixel, format, &timing, &sample));
    NSMutableDictionary *attachment = ((NSArray *)CMSampleBufferGetSampleAttachmentsArray(sample, true))[0];
    [attachment addEntriesFromDictionary:info];
    [s stream:nil didOutputSampleBuffer:sample ofType:SCStreamOutputTypeScreen];
    CFRelease(sample); CFRelease(format);
    if(!asyncQueries)s->windowQueryPending=NO;
}
static bk_screen_damage take(BKScreen *s, void **lease) {
    void *data, *pixel; int size,w,h,sw,sh; long long age; char error[512];
    assert(bk_screen_take_geometry(s, lease, &data, &pixel, &size, &w, &h, &sw, &sh, NULL, &age, error, sizeof(error)) == 1);
    bk_screen_damage d = {0};
    assert(bk_screen_lease_damage(*lease, &d));
    return d;
}
static void expect_rect(bk_screen_dirty_rect r, int x0, int y0, int x1, int y1) {
    assert(r.x0 == x0 && r.y0 == y0 && r.x1 == x1 && r.y1 == y1);
}
static NSData *candidates(CGRect a, CGRect b, CGRect display, CGRect content) {
    return bk_window_move_candidates(bk_window_snapshot(@[window(1,9,a)]),
        bk_window_snapshot(@[window(1,9,b)]), display, content, 384,256);
}
static void geometry_tests(void) {
    CGRect display = CGRectMake(-192,100,192,128), content = CGRectMake(0,0,384,256);
    // Both endpoints must remain on screen when a window enters from the left.
    NSData *data = candidates(CGRectMake(-212,108,100,80), CGRectMake(-180,108,100,80), display, content);
    assert(data.length == sizeof(bk_screen_move));
    bk_screen_move m = *(const bk_screen_move *)data.bytes;
    expect_rect(m.source,0,16,160,176); expect_rect(m.destination,64,16,224,176);
    data = candidates(CGRectMake(-60,108,100,80), CGRectMake(-28,108,100,80), display, content);
    assert(data.length == sizeof(bk_screen_move)); // Partial window tiles reach GPU validation.
    // Padded output, 1 pixel per point; a non-tile-aligned translation is valid.
    content = CGRectMake(64,32,192,128);
    data = candidates(CGRectMake(-184,108,100,80), CGRectMake(-181,113,100,80), display, content);
    assert(data.length == sizeof(bk_screen_move)); m = *(const bk_screen_move *)data.bytes;
    expect_rect(m.source,72,40,172,120); expect_rect(m.destination,75,45,175,125);
    assert(!candidates(CGRectMake(-184,108,100,80), CGRectMake(-183.5,108,100,80), display, content).length);
    assert(!candidates(CGRectMake(-184,108,100,80), CGRectMake(-181,108,101,80), display, content).length);
    assert(!candidates(CGRectMake(-184,108,100,80), CGRectMake(-184,108,100,80), display, content).length);
    assert(!candidates(CGRectMake(-184,108,100,80), CGRectMake(1e30,108,100,80), display, content).length);
    NSData *old = bk_window_snapshot(@[window(1,9,CGRectMake(-184,108,100,80))]);
    for (NSArray *list in @[@[], @[window(2,9,CGRectMake(-181,108,100,80))],
                            @[window(1,10,CGRectMake(-181,108,100,80))]])
        assert(!bk_window_move_candidates(old,bk_window_snapshot(list),display,content,384,256).length);
    assert(!bk_window_snapshot(nil));
    for (NSDictionary *bad in @[@{(id)kCGWindowLayer:@1}, @{(id)kCGWindowAlpha:@0},
                                 @{(id)kCGWindowIsOnscreen:@NO}, @{(id)kCGWindowNumber:@"1"},
                                 @{(id)kCGWindowBounds:@{}}, @{(id)kCGWindowOwnerPID:@0}]) {
        NSMutableDictionary *entry = [[window(1,9,CGRectMake(1,1,100,80)) mutableCopy] autorelease];
        [entry addEntriesFromDictionary:bad];
        assert(!bk_window_snapshot(@[entry]).length);
    }
}
static void virtual_dictionary_test(OSType format) {
    // Reproduce the reported native-pixel virtual desktop dimensions and SCK
    // dictionary attachments. Pixel contents are not read during hint generation.
    BKScreen *s = [BKScreen new]; captureLock = s->lock;
    s->width = s->sourceWidth = 1588; s->height = s->sourceHeight = 768;
    s->damageDisplay = 123; displayBounds = CGRectMake(0,0,1588,768);
    bk_screen_set_damage(s,1); bk_screen_set_window_moves(s,1);
    CVPixelBufferRef pixel = NULL;
    assert(!CVPixelBufferCreate(NULL,1588,768,format,NULL,&pixel));
    NSMutableDictionary *info = metadata();
    info[SCStreamFrameInfoScaleFactor] = @1;
    id content = [(id)CGRectCreateDictionaryRepresentation(displayBounds) autorelease];
    info[SCStreamFrameInfoContentRect] = content;
    info[SCStreamFrameInfoDirtyRects] = @[content];
    windowList = @[window(1,9,CGRectMake(80,100,900,600))];
    void *lease = NULL;
    deliver(s,pixel,info); take(s,&lease); bk_screen_release(lease);
    windowList = @[window(1,9,CGRectMake(87,105,900,600))];
    deliver(s,pixel,info); bk_screen_damage d = take(s,&lease);
    assert(d.valid && d.move_count == 1);
    expect_rect(d.moves[0].source,80,100,980,700);
    expect_rect(d.moves[0].destination,87,105,987,705);
    assert(s->windowCandidates == 1 && s->damageValidFrames == 1 && s->dirtyDictRects == 1);
    char detail[1024]; bk_screen_idle_status(s,detail,sizeof(detail));
    assert(strstr(detail,"move_candidates=1") && strstr(detail,"window_count=1") &&
        strstr(detail,"move_checks=1") && strstr(detail,"damage_invalid=1") &&
        strstr(detail,"dirty_rects=1/0/0(dict/value/bad)"));
    printf("1588x768 dictionary regression: %s\n",detail);
    bk_screen_release(lease); [info release]; CFRelease(pixel); [s shutdown]; [s release];
}
static void accumulated_tile_test(void) {
    BKScreen *s = [BKScreen new]; captureLock = s->lock;
    s->width = s->sourceWidth = 768; s->height = s->sourceHeight = 256;
    s->damageDisplay = 123; displayBounds = CGRectMake(0,0,768,256);
    bk_screen_set_damage(s,1); bk_screen_set_window_moves(s,1);
    CVPixelBufferRef pixel = NULL;
    assert(!CVPixelBufferCreate(NULL,768,256,kCVPixelFormatType_32BGRA,NULL,&pixel));
    NSMutableDictionary *info = metadata();
    info[SCStreamFrameInfoScaleFactor] = @1;
    info[SCStreamFrameInfoContentRect] = [(id)CGRectCreateDictionaryRepresentation(displayBounds) autorelease];
    void *lease = NULL;
    windowList = @[window(1,9,CGRectMake(64,32,384,192))];
    deliver(s,pixel,info); bk_screen_damage d = take(s,&lease);
    uint64_t baseline = d.sequence;
    bk_screen_release(lease);
    // Four moving frames are replaced before a stationary fifth is consumed.
    // A missing dirty list must not invalidate known window motion.
    for (NSNumber *x in @[@80,@112,@160,@192]) {
        windowList = @[window(1,9,CGRectMake(x.intValue,32,384,192))];
        if (x.intValue==112) [info removeObjectForKey:SCStreamFrameInfoDirtyRects];
        else info[SCStreamFrameInfoDirtyRects] = @[dirty_rect(CGRectMake(0,0,768,256))];
        deliver(s,pixel,info);
    }
    info[SCStreamFrameInfoDirtyRects] = @[];
    deliver(s,pixel,info); d = take(s,&lease);
    assert(d.coalesced && !d.valid && !d.move_count && d.tile_count == 48);
    assert(d.tile_previous == baseline && d.sequence == baseline+5);
    assert(d.tiles[12+4].dx==128 && d.tiles[12+4].dy==0);
    assert(d.tiles[4].dx==128); // Window top edge is included, not clipped inward.
    // An unrecorded SCK callback breaks dirty continuity, but geometry can still
    // bridge directly from the last observed window position.
    uint64_t previous = d.sequence;
    [s stream:nil didOutputSampleBuffer:NULL ofType:SCStreamOutputTypeScreen];
    windowList = @[window(1,9,CGRectMake(199,32,384,192))];
    info[SCStreamFrameInfoDirtyRects] = @[dirty_rect(CGRectMake(0,0,768,256))];
    deliver(s,pixel,info);
    assert(d.tiles[16].dx==128); // Leased grid is immutable.
    bk_screen_release(lease); d = take(s,&lease);
    assert(d.tile_previous==previous && d.sequence==previous+2 && d.tiles[16].dx==7);
    bk_screen_release(lease);
    [info release]; CFRelease(pixel); [s shutdown]; [s release];
    puts("accumulated tiles: four drops, stopped frame, window edges, invalid dirty metadata and acquisition gap passed");
}
static void async_query_test(void){
    asyncQueries=YES;
    BKScreen *s=[BKScreen new];s->width=s->sourceWidth=384;s->height=s->sourceHeight=256;s->damageDisplay=123;captureLock=s->lock;
    displayBounds=CGRectMake(0,0,192,128);windowList=@[window(1,9,CGRectMake(10,10,100,80))];
    CVPixelBufferRef pixel=NULL;assert(!CVPixelBufferCreate(NULL,384,256,kCVPixelFormatType_32BGRA,NULL,&pixel));
    NSMutableDictionary *info=metadata();bk_screen_set_damage(s,1);bk_screen_set_window_moves(s,1);
    queryGate=dispatch_semaphore_create(0);queryEntered=dispatch_semaphore_create(0);
    deliver(s,pixel,info);
    assert(!dispatch_semaphore_wait(queryEntered,dispatch_time(DISPATCH_TIME_NOW,NSEC_PER_SEC)));
    int before=queries;
    for(int i=0;i<5;i++){deliver(s,pixel,info);void *lease=NULL;take(s,&lease);bk_screen_release(lease);}
    assert(queries==before&&s->windowQueryPending); // Coalesced; captures still arrive.
    bk_screen_set_window_moves(s,0);bk_screen_set_window_moves(s,1);
    dispatch_semaphore_signal(queryGate);dispatch_sync(s->windowQueue,^{});
    assert(!s->windowSnapshot); // Results from the old policy cannot return.
    dispatch_release(queryGate);dispatch_release(queryEntered);queryGate=queryEntered=NULL;
    deliver(s,pixel,info);dispatch_sync(s->windowQueue,^{});assert(s->windowSnapshot);
    queryGate=dispatch_semaphore_create(0);queryEntered=dispatch_semaphore_create(0);
    [s requestWindowSnapshot];assert(!dispatch_semaphore_wait(queryEntered,dispatch_time(DISPATCH_TIME_NOW,NSEC_PER_SEC)));
    [s shutdown]; // Must not wait for the blocked query.
    dispatch_semaphore_signal(queryGate);dispatch_sync(s->windowQueue,^{});
    dispatch_release(queryGate);dispatch_release(queryEntered);queryGate=queryEntered=NULL;
    [s release];[info release];CFRelease(pixel);
    puts("asynchronous windows: blocked query, live capture, coalescing, stale generation and shutdown passed");
}
int main(int argc, char **argv) { @autoreleasepool {
    if(argc==2&&!strcmp(argv[1],"--async")){async_query_test();return 0;}
    dictionaryRects = argc == 2 && !strcmp(argv[1], "--dictionary");
    geometry_tests();
    BKScreen *s = [BKScreen new];
    s->width = s->sourceWidth = 384; s->height = s->sourceHeight = 256;
    s->damageDisplay = 123; captureLock = s->lock;
    displayBounds = CGRectMake(-192,100,192,128);
    windowList = @[window(1,9,CGRectMake(-184,108,100,80))];
    CVPixelBufferRef pixel = NULL;
    assert(!CVPixelBufferCreate(NULL,384,256,kCVPixelFormatType_32BGRA,NULL,&pixel));
    NSMutableDictionary *info = metadata(); void *lease = NULL;
    bk_screen_set_damage(s,1);
    deliver(s,pixel,info); take(s,&lease); bk_screen_release(lease);
    assert(queries == 0); // VNC dirty rectangles must not enumerate windows.
    bk_screen_set_window_moves(s,1);
    deliver(s,pixel,info); bk_screen_damage d = take(s,&lease);
    assert(d.valid && !d.move_count && queries == 1); bk_screen_release(lease);
    windowList = @[window(1,9,CGRectMake(-180,111,100,80))];
    deliver(s,pixel,info); d = take(s,&lease);
    assert(d.valid && !d.coalesced && d.move_count == 1 && d.count == 3);
    expect_rect(d.moves[0].source,16,16,216,176);
    expect_rect(d.moves[0].destination,24,22,224,182);
    uint64_t baseline = d.sequence;
    // Retained move storage survives replacement; skipped captures cannot replay moves.
    windowList = @[window(1,9,CGRectMake(-176,114,100,80))]; deliver(s,pixel,info);
    windowList = @[window(1,9,CGRectMake(-172,117,100,80))]; deliver(s,pixel,info);
    expect_rect(d.moves[0].source,16,16,216,176); bk_screen_release(lease);
    d = take(s,&lease);
    assert(d.valid && d.coalesced && !d.move_count && d.previous == baseline && d.count);
    // Endpoints appended to dirty rectangles survive coalescing.
    assert(d.rects[0].x1 >= 256 && d.rects[0].y1 >= 64); bk_screen_release(lease);
    int before = queries;
    info[SCStreamFrameInfoStatus] = @(SCFrameStatusIdle);
    deliver(s,pixel,info); assert(queries == before);
    info[SCStreamFrameInfoStatus] = @(SCFrameStatusComplete);
    info[SCStreamFrameInfoDirtyRects] = @[];
    deliver(s,pixel,info); d = take(s,&lease);
    assert(d.valid && !d.move_count && !d.count && queries == before); bk_screen_release(lease);
    info[SCStreamFrameInfoDirtyRects] = @[dirty_rect(CGRectZero)];
    deliver(s,pixel,info); d = take(s,&lease);
    assert(d.valid && !d.move_count && !d.count && queries == before); bk_screen_release(lease);
    info[SCStreamFrameInfoDirtyRects] = @[dirty_rect(CGRectMake(1,1,1,1))];
    [s stream:nil didOutputSampleBuffer:NULL ofType:SCStreamOutputTypeScreen];
    windowList = @[window(1,9,CGRectMake(-168,120,100,80))];
    deliver(s,pixel,info); d = take(s,&lease); assert(!d.move_count); bk_screen_release(lease);
    windowList = @[window(1,9,CGRectMake(-164,123,100,80))];
    deliver(s,pixel,info); d = take(s,&lease); assert(d.move_count == 1); bk_screen_release(lease);
    // Enumeration failure affects hints only, not SCK dirty validity.
    windowList = nil;
    deliver(s,pixel,info); d = take(s,&lease); assert(d.valid && !d.move_count); bk_screen_release(lease);
    windowList = @[window(1,9,CGRectMake(-160,126,100,80))];
    deliver(s,pixel,info); d = take(s,&lease); assert(!d.move_count); bk_screen_release(lease);
    displayBounds.origin.x -= 10;
    windowList = @[window(1,9,CGRectMake(-156,129,100,80))];
    deliver(s,pixel,info); d = take(s,&lease); assert(!d.move_count); bk_screen_release(lease);
    bk_screen_set_window_moves(s,0); before = queries;
    deliver(s,pixel,info); d = take(s,&lease); assert(d.valid && !d.move_count && queries == before); bk_screen_release(lease);
    bk_screen_set_window_moves(s,1);
    deliver(s,pixel,info); d = take(s,&lease); assert(!d.move_count); bk_screen_release(lease);
    [info release]; CFRelease(pixel); [s shutdown]; [s release];
    virtual_dictionary_test(kCVPixelFormatType_32BGRA);virtual_dictionary_test(kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange);
    accumulated_tile_test();
    puts("window metadata: Retina, clipping, identity, continuity, coalescing, lease lifetime and query policy passed");
} return 0; }
