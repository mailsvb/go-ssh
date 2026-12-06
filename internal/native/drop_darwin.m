//go:build darwin && !ios

#import <AppKit/AppKit.h>
#import <objc/runtime.h>
#include "_cgo_export.h"

// Gio's view implements no NSDraggingDestination methods, so they are
// added to its class at runtime and forwarded to Go.

static NSPoint gioPoint(NSView *view, id<NSDraggingInfo> info) {
	NSPoint p = [view convertPoint:[info draggingLocation] fromView:nil];
	CGFloat scale = view.window != nil ? view.window.backingScaleFactor : 1;
	return NSMakePoint(p.x * scale, (view.bounds.size.height - p.y) * scale);
}

static NSArray<NSURL *> *fileURLs(id<NSDraggingInfo> info) {
	return [[info draggingPasteboard] readObjectsForClasses:@[ NSURL.class ]
	                                                options:@{NSPasteboardURLReadingFileURLsOnlyKey : @YES}];
}

static NSDragOperation dragOver(id self, SEL _cmd, id<NSDraggingInfo> info) {
	// Our own drags (files leaving the panel) are not uploads.
	if ([info draggingSource] != nil || fileURLs(info).count == 0) {
		return NSDragOperationNone;
	}
	NSPoint p = gioPoint(self, info);
	return gosshDragOver(p.x, p.y) ? NSDragOperationCopy : NSDragOperationNone;
}

static void dragExited(id self, SEL _cmd, id<NSDraggingInfo> info) {
	gosshDragExit();
}

static BOOL performDrag(id self, SEL _cmd, id<NSDraggingInfo> info) {
	if ([info draggingSource] != nil) {
		return NO;
	}
	NSMutableData *d = [NSMutableData data];
	for (NSURL *u in fileURLs(info)) {
		const char *s = u.fileSystemRepresentation;
		[d appendBytes:s length:strlen(s) + 1];
	}
	NSPoint p = gioPoint(self, info);
	BOOL ok = d.length > 0 && gosshDrop(p.x, p.y, (char *)d.bytes, (int)d.length);
	if (!ok) {
		gosshDragExit();
	}
	return ok;
}

static void concludeDrag(id self, SEL _cmd, id<NSDraggingInfo> info) {
	gosshDragExit();
}

void gossh_attachDrop(CFTypeRef viewRef) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSView *view = (__bridge NSView *)viewRef;
		Class c = [view class];
		static dispatch_once_t once;
		dispatch_once(&once, ^{
			class_addMethod(c, @selector(draggingEntered:), (IMP)dragOver, "Q@:@");
			class_addMethod(c, @selector(draggingUpdated:), (IMP)dragOver, "Q@:@");
			class_addMethod(c, @selector(draggingExited:), (IMP)dragExited, "v@:@");
			class_addMethod(c, @selector(performDragOperation:), (IMP)performDrag, "B@:@");
			class_addMethod(c, @selector(concludeDragOperation:), (IMP)concludeDrag, "v@:@");
		});
		[view registerForDraggedTypes:@[ NSPasteboardTypeFileURL ]];
	});
}
