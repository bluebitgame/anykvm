// Verify rich publication without touching the real clipboard or HTML importer.
#import <AppKit/AppKit.h>
#include <assert.h>
#include <string.h>
static NSMutableDictionary *flavors;
static NSInteger revision;
@interface FakePasteboard : NSObject
+ (instancetype)generalPasteboard;
- (NSInteger)changeCount;
- (NSInteger)clearContents;
- (BOOL)setData:(NSData *)data forType:(NSPasteboardType)type;
- (BOOL)setString:(NSString *)text forType:(NSPasteboardType)type;
- (NSData *)dataForType:(NSPasteboardType)type;
- (NSString *)stringForType:(NSPasteboardType)type;
- (NSArray *)readObjectsForClasses:(NSArray *)classes options:(NSDictionary *)options;
@end
@implementation FakePasteboard
+ (instancetype)generalPasteboard { static FakePasteboard *board; if(!board) board=[self new]; return board; }
- (NSInteger)changeCount { return revision; }
- (NSInteger)clearContents { [flavors removeAllObjects]; return ++revision; }
- (BOOL)setData:(NSData *)data forType:(NSPasteboardType)type { flavors[type]=data;return YES; }
- (BOOL)setString:(NSString *)text forType:(NSPasteboardType)type { flavors[type]=[text dataUsingEncoding:NSUTF8StringEncoding];return YES; }
- (NSData *)dataForType:(NSPasteboardType)type { return flavors[type]; }
- (NSString *)stringForType:(NSPasteboardType)type { return [[[NSString alloc]initWithData:flavors[type] encoding:NSUTF8StringEncoding]autorelease]; }
- (NSArray *)readObjectsForClasses:(NSArray *)classes options:(NSDictionary *)options { (void)classes;(void)options;return @[]; }
@end
@interface ForbiddenHTMLImporter : NSObject
@property(readonly) NSString *string;
- (instancetype)initWithHTML:(NSData *)data documentAttributes:(NSDictionary **)attributes;
- (instancetype)initWithRTF:(NSData *)data documentAttributes:(NSDictionary **)attributes;
@end
@implementation ForbiddenHTMLImporter
- (instancetype)initWithHTML:(NSData *)data documentAttributes:(NSDictionary **)attributes { abort(); }
- (instancetype)initWithRTF:(NSData *)data documentAttributes:(NSDictionary **)attributes { abort(); }
- (NSString *)string { return nil; }
@end
#define NSPasteboard FakePasteboard
#define NSAttributedString ForbiddenHTMLImporter
#import "../clipboard_darwin.m"
int bk_mainloop_active(void) { return 0; }
int bk_clipboard_file_offer_ready(uint64_t offer) { (void)offer;return 1; }
int main(void) {
 @autoreleasepool {
  flavors=[NSMutableDictionary new];
  const char *html="<p>Hello &amp; world</p><img src='https://example.invalid/never-load'>";
  const char *plain="Hello & world";
  uint64_t change=0;
  assert(bk_clipboard_write_rich(html,strlen(html),NULL,0,plain,strlen(plain),&change));
  assert(change==(uint64_t)revision);
  assert([flavors[NSPasteboardTypeHTML] isEqualToData:[NSData dataWithBytes:html length:strlen(html)]]);
  assert([[FakePasteboard.generalPasteboard stringForType:NSPasteboardTypeString] isEqualToString:@"Hello & world"]);
  assert(!flavors[NSPasteboardTypeRTF]);
  assert(bk_clipboard_write_rich(html,strlen(html),NULL,0,"",0,&change));
  assert([[FakePasteboard.generalPasteboard stringForType:NSPasteboardTypeString] isEqualToString:@""]);
  assert(!bk_clipboard_write_rich(html,strlen(html),NULL,0,NULL,1,&change));
  [flavors release];flavors=nil;
 }
 return 0;
}
