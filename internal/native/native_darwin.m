//go:build darwin && !ios

#import <AppKit/AppKit.h>
#include <stdint.h>
#include "_cgo_export.h"

// Hands the chosen paths to Go as NUL-terminated strings, or NULL when the
// dialog was cancelled.
static void finish(uintptr_t id, NSArray<NSURL *> *urls) {
	if (urls.count == 0) {
		gosshDialogDone(id, NULL, 0);
		return;
	}
	NSMutableData *d = [NSMutableData data];
	for (NSURL *u in urls) {
		const char *s = u.fileSystemRepresentation;
		[d appendBytes:s length:strlen(s) + 1];
	}
	gosshDialogDone(id, (char *)d.bytes, (int)d.length);
}

static void present(NSSavePanel *p, NSView *view, void (^done)(NSModalResponse)) {
	NSWindow *w = view.window;
	if (w != nil) {
		[p beginSheetModalForWindow:w completionHandler:done];
	} else {
		done([p runModal]);
	}
}

void gossh_openFiles(CFTypeRef viewRef, uintptr_t id, const char *title) {
	NSString *t = [NSString stringWithUTF8String:title];
	dispatch_async(dispatch_get_main_queue(), ^{
		NSView *view = (__bridge NSView *)viewRef;
		NSOpenPanel *p = [NSOpenPanel openPanel];
		p.canChooseFiles = YES;
		p.canChooseDirectories = NO;
		p.allowsMultipleSelection = YES;
		p.resolvesAliases = YES;
		p.message = t;
		p.prompt = @"Upload";
		present(p, view, ^(NSModalResponse r) {
			finish(id, r == NSModalResponseOK ? p.URLs : @[]);
		});
	});
}

void gossh_openKeyFile(CFTypeRef viewRef, uintptr_t id, const char *title, const char *dir) {
	NSString *t = [NSString stringWithUTF8String:title];
	NSString *d = [NSString stringWithUTF8String:dir];
	dispatch_async(dispatch_get_main_queue(), ^{
		NSView *view = (__bridge NSView *)viewRef;
		NSOpenPanel *p = [NSOpenPanel openPanel];
		p.canChooseFiles = YES;
		p.canChooseDirectories = NO;
		p.allowsMultipleSelection = NO;
		p.resolvesAliases = YES;
		p.showsHiddenFiles = YES;
		p.message = t;
		p.prompt = @"Choose";
		if (d.length > 0) {
			p.directoryURL = [NSURL fileURLWithPath:d isDirectory:YES];
		}
		present(p, view, ^(NSModalResponse r) {
			finish(id, r == NSModalResponseOK ? p.URLs : @[]);
		});
	});
}

void gossh_saveFile(CFTypeRef viewRef, uintptr_t id, const char *title, const char *name) {
	NSString *t = [NSString stringWithUTF8String:title];
	NSString *n = [NSString stringWithUTF8String:name];
	dispatch_async(dispatch_get_main_queue(), ^{
		NSView *view = (__bridge NSView *)viewRef;
		NSSavePanel *p = [NSSavePanel savePanel];
		p.nameFieldStringValue = n;
		p.message = t;
		p.prompt = @"Download";
		p.canCreateDirectories = YES;
		present(p, view, ^(NSModalResponse r) {
			finish(id, (r == NSModalResponseOK && p.URL != nil) ? @[p.URL] : @[]);
		});
	});
}
