//go:build darwin && !ios

#import <AppKit/AppKit.h>
#import <UniformTypeIdentifiers/UniformTypeIdentifiers.h>
#include "_cgo_export.h"

// Dragging a remote file out of the window: an NSFilePromiseProvider tells
// the drop target (Finder) a file will exist, and the target asks for it
// with a destination URL once the user drops it. Go downloads into that
// URL on our own operation queue, so the main thread stays free.

@interface GosshDragSource : NSObject <NSFilePromiseProviderDelegate, NSDraggingSource>
@property uintptr_t dragID;
@property(copy) NSString *fileName;
@property(weak) NSView *view;
@end

static NSOperationQueue *promiseQueue(void) {
	static NSOperationQueue *q;
	static dispatch_once_t once;
	dispatch_once(&once, ^{
		q = [[NSOperationQueue alloc] init];
		q.name = @"go-ssh file promises";
		q.qualityOfService = NSQualityOfServiceUserInitiated;
	});
	return q;
}

// Drags in flight keep their source alive; AppKit holds them weakly.
static NSMutableSet *liveSources;

@implementation GosshDragSource

- (NSString *)filePromiseProvider:(NSFilePromiseProvider *)provider fileNameForType:(NSString *)fileType {
	return self.fileName;
}

- (NSOperationQueue *)operationQueueForFilePromiseProvider:(NSFilePromiseProvider *)provider {
	return promiseQueue();
}

- (void)filePromiseProvider:(NSFilePromiseProvider *)provider
          writePromiseToURL:(NSURL *)url
          completionHandler:(void (^)(NSError *))completionHandler {
	char *err = gosshPromiseWrite(self.dragID, (char *)url.fileSystemRepresentation);
	NSError *e = nil;
	if (err != NULL) {
		NSString *msg = [NSString stringWithUTF8String:err];
		free(err);
		e = [NSError errorWithDomain:@"go-ssh" code:1 userInfo:@{NSLocalizedDescriptionKey : msg ?: @"download failed"}];
	}
	completionHandler(e);
	gosshPromiseDone(self.dragID);
	dispatch_async(dispatch_get_main_queue(), ^{
		[liveSources removeObject:self];
	});
}

- (NSDragOperation)draggingSession:(NSDraggingSession *)session
    sourceOperationMaskForDraggingContext:(NSDraggingContext)context {
	return context == NSDraggingContextOutsideApplication ? NSDragOperationCopy : NSDragOperationNone;
}

- (void)draggingSession:(NSDraggingSession *)session
           endedAtPoint:(NSPoint)screenPoint
              operation:(NSDragOperation)operation {
	BOOL dropped = operation != NSDragOperationNone;
	// AppKit swallowed the mouse-up during the drag; hand Gio one so it
	// does not think the button is still down.
	NSView *view = self.view;
	NSWindow *w = view.window;
	if (w != nil) {
		NSPoint p = [w mouseLocationOutsideOfEventStream];
		NSEvent *up = [NSEvent mouseEventWithType:NSEventTypeLeftMouseUp
		                                 location:p
		                            modifierFlags:0
		                                timestamp:[[NSProcessInfo processInfo] systemUptime]
		                             windowNumber:w.windowNumber
		                                  context:nil
		                              eventNumber:0
		                               clickCount:1
		                                 pressure:0];
		[view mouseUp:up];
	}
	gosshDragEnded(self.dragID, dropped ? 1 : 0);
	if (!dropped) {
		[liveSources removeObject:self];
	}
}

@end

static NSEvent *dragEvent(NSView *view) {
	NSEvent *e = [NSApp currentEvent];
	if (e != nil && e.window == view.window &&
	    (e.type == NSEventTypeLeftMouseDragged || e.type == NSEventTypeLeftMouseDown)) {
		return e;
	}
	NSWindow *w = view.window;
	return [NSEvent mouseEventWithType:NSEventTypeLeftMouseDragged
	                          location:[w mouseLocationOutsideOfEventStream]
	                     modifierFlags:0
	                         timestamp:[[NSProcessInfo processInfo] systemUptime]
	                      windowNumber:w.windowNumber
	                           context:nil
	                       eventNumber:0
	                        clickCount:1
	                          pressure:1];
}

void gossh_beginDrag(CFTypeRef viewRef, uintptr_t dragID, const char *cname) {
	NSString *name = [NSString stringWithUTF8String:cname];
	dispatch_async(dispatch_get_main_queue(), ^{
		NSView *view = (__bridge NSView *)viewRef;
		if (view.window == nil) {
			gosshDragEnded(dragID, 0);
			return;
		}
		if (liveSources == nil) {
			liveSources = [NSMutableSet set];
		}
		GosshDragSource *src = [[GosshDragSource alloc] init];
		src.dragID = dragID;
		src.fileName = name;
		src.view = view;
		[liveSources addObject:src];

		UTType *type = nil;
		if (name.pathExtension.length > 0) {
			type = [UTType typeWithFilenameExtension:name.pathExtension];
		}
		if (type == nil) {
			type = UTTypeData;
		}
		NSFilePromiseProvider *provider = [[NSFilePromiseProvider alloc] initWithFileType:type.identifier delegate:src];

		NSEvent *event = dragEvent(view);
		NSPoint p = [view convertPoint:event.locationInWindow fromView:nil];
		NSImage *icon = [[NSWorkspace sharedWorkspace] iconForContentType:type];
		icon.size = NSMakeSize(32, 32);
		NSDraggingItem *item = [[NSDraggingItem alloc] initWithPasteboardWriter:provider];
		[item setDraggingFrame:NSMakeRect(p.x - 16, p.y - 16, 32, 32) contents:icon];
		[view beginDraggingSessionWithItems:@[ item ] event:event source:src];
	});
}
