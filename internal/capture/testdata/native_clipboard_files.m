#import <AppKit/AppKit.h>
#include "../clipboard_darwin.h"
#include <assert.h>
#include <fcntl.h>
#include <sys/file.h>
#include <unistd.h>
// Include production code so the fixture can test the internal retirement
// timer with expired timestamps, without touching the general pasteboard.
#include "../clipboard_files_darwin.m"

static NSString *sourcePath;
static NSUInteger downloads;
static BOOL failDownload;
static NSMutableDictionary *ownedDirectories;
static dispatch_semaphore_t downloadEntered, downloadResume;

// The Go ownership tests cover filesystem identity. This native fixture checks
// lease lifetime and that callbacks use the immutable offer ID, never a URL.
void bk_clipboard_fail_files(uint64_t offer) {
    NSString *directory = ownedDirectories[@(offer)];
    if (directory) unlink([[directory stringByAppendingPathComponent:@"file.txt"] fileSystemRepresentation]);
}
void bk_clipboard_cleanup_files(uint64_t offer) {
    NSString *directory = ownedDirectories[@(offer)];
    if (!directory) return;
    bk_clipboard_fail_files(offer);
    unlink([[directory stringByAppendingPathComponent:@".lock"] fileSystemRepresentation]);
    assert(rmdir(directory.fileSystemRepresentation) == 0);
}

int bk_mainloop_active(void) { return 0; }
int bk_clipboard_materialize(uint64_t offer) {
    (void)offer;
    downloads++;
    if (failDownload) return 0;
    NSString *path = [sourcePath copy];
    if (downloadEntered) {
        dispatch_semaphore_signal(downloadEntered);
        dispatch_semaphore_wait(downloadResume, DISPATCH_TIME_FOREVER);
    }
    [NSThread sleepForTimeInterval:0.1];
    BOOL ready = [@"complete remote file" writeToFile:path atomically:NO encoding:NSUTF8StringEncoding error:NULL];
    [path release];
    return ready ? 1 : 0;
}

static void testLease(BOOL failing, BOOL moving) {
    NSString *directory = [NSTemporaryDirectory() stringByAppendingPathComponent:NSUUID.UUID.UUIDString];
    sourcePath = [directory stringByAppendingPathComponent:@"file.txt"];
    NSFileManager *fm = NSFileManager.defaultManager;
    assert([fm createDirectoryAtPath:directory withIntermediateDirectories:YES attributes:nil error:NULL]);
    assert([fm createFileAtPath:sourcePath contents:[NSData data] attributes:nil]);
    int fd = open([[directory stringByAppendingPathComponent:@".lock"] fileSystemRepresentation], O_CREAT|O_RDWR, 0600);
    assert(fd >= 0 && flock(fd, LOCK_EX|LOCK_NB) == 0);
    ownedDirectories[@1] = directory;
    NSAutoreleasePool *pool = [[NSAutoreleasePool alloc] init];
    id lease = [[NSClassFromString(@"BKDeferredClipboardLease") alloc] init];
    [lease setValue:directory forKey:@"directory"];
    [lease setValue:@(fd) forKey:@"lockFD"];
    [lease setValue:@1 forKey:@"offer"];
    id<NSFilePresenter> presenter = [[NSClassFromString(@"BKDeferredFilePresenter") alloc] init];
    [(id)presenter setValue:[NSURL fileURLWithPath:sourcePath] forKey:@"presentedItemURL"];
    [(id)presenter setValue:lease forKey:@"lease"];
    [lease release];
    failDownload = failing;
    NSUInteger before = downloads;
    assert([[fm attributesOfItemAtPath:sourcePath error:NULL][NSFileSize] unsignedLongLongValue] == 0);
    __block void (^finished)(void) = nil;
    void (^accessor)(void (^)(void)) = ^(void (^reacquirer)(void)) {
        assert(downloads == before+1);
        if (failing) assert(![fm fileExistsAtPath:sourcePath]);
        else assert([[NSString stringWithContentsOfFile:sourcePath encoding:NSUTF8StringEncoding error:NULL] isEqual:@"complete remote file"]);
        finished = [reacquirer copy];
    };
    if (moving) [presenter relinquishPresentedItemToWriter:accessor];
    else [presenter relinquishPresentedItemToReader:accessor];
    if (!failing) {
        [presenter savePresentedItemChangesWithCompletionHandler:^(NSError *err) { assert(!err); }];
        assert(downloads == before+1); // A second paste reuses complete content.
    }
    NSString *target = nil;
    if (moving) {
        target = [[NSTemporaryDirectory() stringByAppendingPathComponent:NSUUID.UUID.UUIDString] copy];
        assert([fm moveItemAtPath:sourcePath toPath:target error:NULL]);
        [presenter presentedItemDidMoveToURL:[NSURL fileURLWithPath:target]];
    }
    [presenter release];
    [pool drain]; // Atomic property getters can retain through autorelease pools.
    assert([fm fileExistsAtPath:directory]); // A reader owns the temporary files.
    finished();
    [finished release];
    assert(![fm fileExistsAtPath:directory]);
    if (moving) { assert([fm fileExistsAtPath:target]); assert([fm removeItemAtPath:target error:NULL]); [target release]; }
}

static void testRetiredCollection(void) {
    NSString *directory = [NSTemporaryDirectory() stringByAppendingPathComponent:NSUUID.UUID.UUIDString];
    NSFileManager *fm = NSFileManager.defaultManager;
    assert([fm createDirectoryAtPath:directory withIntermediateDirectories:YES attributes:nil error:NULL]);
    ownedDirectories[@2] = directory;
    @autoreleasepool {
        BKDeferredClipboardLease *lease = [[BKDeferredClipboardLease alloc] init];
        lease.directory = directory;
        lease.offer = 2;
        lease.lockFD = -1;
        lease.ready = YES;
        BKDeferredFilePresenter *presenter = [[BKDeferredFilePresenter alloc] init];
        presenter.presentedItemURL = [NSURL fileURLWithPath:[directory stringByAppendingPathComponent:@"file"]];
        presenter.lease = lease;
        NSOperationQueue *queue = [[NSOperationQueue alloc] init];
        presenter.presentedItemOperationQueue = queue;
        [queue release];
        [NSFileCoordinator addFilePresenter:presenter];
        if (!BKDeferredOffers) BKDeferredOffers = [[NSMutableDictionary alloc] init];
        BKDeferredOffers[@2] = @[presenter];
        assert(bk_clipboard_file_offer_ready(2) == 1);
        lease.ready = NO;
        assert(bk_clipboard_file_offer_ready(2) == 0);
        lease.ready = YES;
        __block void (^finished)(void) = nil;
        [presenter relinquishPresentedItemToReader:^(void (^reacquirer)(void)) { finished = [reacquirer copy]; }];
        lease.lastAccess = 0;
        retireOfferWhenIdle(2);
        assert(BKDeferredOffers[@2] && [fm fileExistsAtPath:directory]);
        finished();
        [finished release];
        // An idle gap still retains the folder for its later siblings.
        retireOfferWhenIdle(2);
        assert(BKDeferredOffers[@2]);
        lease.lastAccess = 0;
        retireOfferWhenIdle(2);
        assert(!BKDeferredOffers[@2]);
        [presenter release];
        [lease release];
    }
    assert(![fm fileExistsAtPath:directory]);
}

static void testRetirementDuringDownload(void) {
    NSString *directory = [NSTemporaryDirectory() stringByAppendingPathComponent:NSUUID.UUID.UUIDString];
    assert([NSFileManager.defaultManager createDirectoryAtPath:directory withIntermediateDirectories:YES attributes:nil error:NULL]);
    ownedDirectories[@3] = directory;
    sourcePath = [directory stringByAppendingPathComponent:@"file.txt"];
    assert([NSFileManager.defaultManager createFileAtPath:sourcePath contents:[NSData data] attributes:nil]);
    failDownload = NO;
    downloadEntered = dispatch_semaphore_create(0);
    downloadResume = dispatch_semaphore_create(0);
    dispatch_semaphore_t finished = dispatch_semaphore_create(0);
    BKDeferredClipboardLease *old = [BKDeferredClipboardLease new];old.offer = 3;old.directory = directory;
    BKDeferredFilePresenter *presenter = [BKDeferredFilePresenter new];presenter.lease = old;
    presenter.presentedItemURL = [NSURL fileURLWithPath:sourcePath];
    NSOperationQueue *queue = [NSOperationQueue new];queue.maxConcurrentOperationCount = 1;
    presenter.presentedItemOperationQueue = queue;[queue release];
    [NSFileCoordinator addFilePresenter:presenter];
    BKDeferredOffers[@3] = @[presenter];
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_UTILITY, 0), ^{
        @autoreleasepool { assert([presenter ensureContent] != nil); }
        dispatch_semaphore_signal(finished);
    });
    assert(dispatch_semaphore_wait(downloadEntered, dispatch_time(DISPATCH_TIME_NOW, 5*NSEC_PER_SEC)) == 0);
    // Retirement must finish while the old reader remains paused.
    dispatch_semaphore_t retired = dispatch_semaphore_create(0);
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_UTILITY, 0), ^{
        @autoreleasepool { bk_clipboard_retire_files(3); }
        dispatch_semaphore_signal(retired);
    });
    assert(dispatch_semaphore_wait(retired, dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC)) == 0);
    BKDeferredClipboardLease *replacement = [BKDeferredClipboardLease new];replacement.ready = YES;
    BKDeferredFilePresenter *next = [BKDeferredFilePresenter new];next.lease = replacement;
    BKDeferredOffers[@4] = @[next];
    dispatch_semaphore_signal(downloadResume);
    assert(dispatch_semaphore_wait(finished, dispatch_time(DISPATCH_TIME_NOW, 5*NSEC_PER_SEC)) == 0);
    assert(!old.ready && old.retired && BKDeferredOffers[@4] && replacement.ready);
    [BKDeferredOffers removeObjectForKey:@4];
    [next release];[replacement release];[presenter release];[old release];
    dispatch_release(retired);dispatch_release(finished);
    dispatch_release(downloadEntered);dispatch_release(downloadResume);
    downloadEntered = downloadResume = NULL;
}

static void testFailedMovedPresenter(void) {
    NSString *directory = [NSTemporaryDirectory() stringByAppendingPathComponent:NSUUID.UUID.UUIDString];
    NSString *target = [NSTemporaryDirectory() stringByAppendingPathComponent:NSUUID.UUID.UUIDString];
    NSFileManager *fm = NSFileManager.defaultManager;
    assert([fm createDirectoryAtPath:directory withIntermediateDirectories:YES attributes:nil error:NULL]);
    sourcePath = [directory stringByAppendingPathComponent:@"file.txt"];
    assert([fm createFileAtPath:sourcePath contents:[NSData data] attributes:nil]);
    assert([fm moveItemAtPath:sourcePath toPath:target error:NULL]);
    ownedDirectories[@5] = directory;
    BKDeferredClipboardLease *lease = [BKDeferredClipboardLease new];lease.offer = 5;
    BKDeferredFilePresenter *presenter = [BKDeferredFilePresenter new];presenter.lease = lease;
    presenter.presentedItemURL = [NSURL fileURLWithPath:sourcePath];
    [presenter presentedItemDidMoveToURL:[NSURL fileURLWithPath:target]];
    failDownload = YES;
    [presenter relinquishPresentedItemToReader:^(void (^reacquirer)(void)) { reacquirer(); }];
    assert([fm fileExistsAtPath:target]);
    [presenter release];[lease release];
    assert([fm removeItemAtPath:target error:NULL]);
}

int main(void) {
    @autoreleasepool {
        ownedDirectories = [NSMutableDictionary new];
        testLease(NO, NO);
        testLease(YES, NO);
        testLease(NO, YES);
        testRetiredCollection();
        testRetirementDuringDownload();
        testFailedMovedPresenter();
        puts("Deferred content, failure, and reader lifetime: PASS");
    }
    return 0;
}
