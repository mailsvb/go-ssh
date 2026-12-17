//go:build darwin && !ios

#import <AppKit/AppKit.h>
#import <objc/runtime.h>
#include "_cgo_export.h"

// The icon in the menu bar with its menu, the same entries in the menu of
// the Dock icon, and hiding the window. All state is used on the main
// thread only.

@interface GosshTray : NSObject
@property(strong) NSStatusItem *item;
@property(strong) NSMenu *menu;
@property(copy) NSString *openText;
@property(copy) NSString *connectText;
@property(copy) NSString *placeholder;
@property(copy) NSArray<NSString *> *connections; // ID, name, ID, name, …
@end

static GosshTray *tray;

// Set while a full-screen window leaves that mode to be hidden afterwards.
static id hideObserver;

@implementation GosshTray

- (NSMenuItem *)itemWithTitle:(NSString *)title action:(SEL)action {
	NSMenuItem *i = [[NSMenuItem alloc] initWithTitle:title action:action keyEquivalent:@""];
	i.target = self;
	return i;
}

- (NSMenuItem *)connectItem {
	NSMenu *sub = [NSMenu new];
	sub.autoenablesItems = NO;
	for (NSUInteger n = 0; n + 1 < self.connections.count; n += 2) {
		NSMenuItem *i = [self itemWithTitle:self.connections[n + 1] action:@selector(connect:)];
		i.representedObject = self.connections[n];
		[sub addItem:i];
	}
	if (sub.numberOfItems == 0) {
		NSMenuItem *i = [self itemWithTitle:self.placeholder ?: @"" action:nil];
		i.enabled = NO;
		[sub addItem:i];
	}
	NSMenuItem *c = [[NSMenuItem alloc] initWithTitle:self.connectText action:nil keyEquivalent:@""];
	c.submenu = sub;
	return c;
}

// The menu without Exit, which the system adds to a Dock menu by itself.
- (NSMenu *)dockMenu {
	NSMenu *m = [NSMenu new];
	[m addItem:[self itemWithTitle:self.openText action:@selector(open:)]];
	[m addItem:[self connectItem]];
	return m;
}

- (void)clicked:(id)sender {
	NSEvent *e = NSApp.currentEvent;
	BOOL menu = e.type == NSEventTypeRightMouseUp ||
		(e.type == NSEventTypeLeftMouseUp && (e.modifierFlags & NSEventModifierFlagControl) != 0);
	if (!menu) {
		gosshTrayOpen();
		return;
	}
	// An item with a menu shows it on every click, so it has one only for
	// this click.
	self.item.menu = self.menu;
	[self.item.button performClick:nil];
	self.item.menu = nil;
}

- (void)open:(id)sender {
	gosshTrayOpen();
}

- (void)connect:(NSMenuItem *)sender {
	NSString *cid = sender.representedObject;
	gosshTrayConnect((char *)cid.UTF8String);
}

- (void)exit:(id)sender {
	gosshTrayExit();
}

@end

// The prompt of the app's logo. As a template image it takes the color the
// menu bar needs.
static NSImage *trayImage(void) {
	NSImage *img = [NSImage imageWithSize:NSMakeSize(18, 18)
	                              flipped:YES
	                       drawingHandler:^BOOL(NSRect r) {
		[NSColor.blackColor set];
		NSBezierPath *p = [NSBezierPath bezierPath];
		p.lineWidth = 2;
		p.lineCapStyle = NSLineCapStyleRound;
		p.lineJoinStyle = NSLineJoinStyleRound;
		[p moveToPoint:NSMakePoint(3, 4.5)];
		[p lineToPoint:NSMakePoint(7.5, 9)];
		[p lineToPoint:NSMakePoint(3, 13.5)];
		[p moveToPoint:NSMakePoint(10, 13.5)];
		[p lineToPoint:NSMakePoint(15, 13.5)];
		[p stroke];
		return YES;
	}];
	img.template = YES;
	img.accessibilityDescription = @"go-ssh";
	return img;
}

static BOOL handleReopen(id self, SEL _cmd, NSApplication *app, BOOL hasVisibleWindows) {
	gosshTrayOpen();
	return NO;
}

static NSMenu *dockMenu(id self, SEL _cmd, NSApplication *app) {
	return [tray dockMenu];
}

// Gio's app delegate handles neither clicks on the Dock icon nor its menu,
// so the methods are added to its class at runtime.
static void extendAppDelegate(void) {
	id<NSApplicationDelegate> del = NSApp.delegate;
	if (del == nil) {
		return;
	}
	Class c = [(NSObject *)del class];
	class_addMethod(c, @selector(applicationShouldHandleReopen:hasVisibleWindows:), (IMP)handleReopen, "B@:@B");
	class_addMethod(c, @selector(applicationDockMenu:), (IMP)dockMenu, "@@:@");
	// AppKit looks up what a delegate implements when it is set.
	NSApp.delegate = nil;
	NSApp.delegate = del;
}

void gossh_startTray(const char *open, const char *connect, const char *exit) {
	NSString *o = [NSString stringWithUTF8String:open];
	NSString *c = [NSString stringWithUTF8String:connect];
	NSString *x = [NSString stringWithUTF8String:exit];
	dispatch_async(dispatch_get_main_queue(), ^{
		if (tray != nil) {
			return;
		}
		tray = [GosshTray new];
		tray.openText = o;
		tray.connectText = c;

		tray.menu = [NSMenu new];
		[tray.menu addItem:[tray itemWithTitle:o action:@selector(open:)]];
		[tray.menu addItem:[tray connectItem]];
		[tray.menu addItem:[NSMenuItem separatorItem]];
		[tray.menu addItem:[tray itemWithTitle:x action:@selector(exit:)]];

		tray.item = [NSStatusBar.systemStatusBar statusItemWithLength:NSSquareStatusItemLength];
		NSStatusBarButton *b = tray.item.button;
		b.image = trayImage();
		b.toolTip = @"go-ssh";
		b.target = tray;
		b.action = @selector(clicked:);
		[b sendActionOn:NSEventMaskLeftMouseUp | NSEventMaskRightMouseUp];
		extendAppDelegate();
	});
}

void gossh_stopTray(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (tray != nil) {
			[NSStatusBar.systemStatusBar removeStatusItem:tray.item];
			tray = nil;
		}
	});
}

void gossh_setTrayConnections(const void *buf, int n, const char *placeholder) {
	NSString *text = [NSString stringWithUTF8String:placeholder];
	NSMutableArray<NSString *> *list = [NSMutableArray array];
	const char *p = buf, *end = p + n;
	while (p < end) {
		// Invalid UTF-8 gives nil; the pairs must stay complete.
		[list addObject:[NSString stringWithUTF8String:p] ?: @"?"];
		p += strlen(p) + 1;
	}
	dispatch_async(dispatch_get_main_queue(), ^{
		if (tray == nil) {
			return;
		}
		tray.connections = list;
		tray.placeholder = text;
		[tray.menu removeItemAtIndex:1];
		[tray.menu insertItem:[tray connectItem] atIndex:1];
	});
}

// Gio stops its display link for a minimized window, but knows no hidden one:
// there the link would run on for frames nobody sees, at about 2 % CPU. So
// hiddenWindow says it is minimized. The method is replaced in NSWindow, as
// AppKit puts windows into a class of its own to observe them.
static __weak NSWindow *hiddenWindow;
static BOOL (*origIsMiniaturized)(id, SEL);

static BOOL isMiniaturized(id self, SEL _cmd) {
	return self == hiddenWindow || origIsMiniaturized(self, _cmd);
}

static void hookIsMiniaturized(void) {
	static dispatch_once_t once;
	dispatch_once(&once, ^{
		Method m = class_getInstanceMethod(NSWindow.class, @selector(isMiniaturized));
		origIsMiniaturized = (BOOL (*)(id, SEL))method_getImplementation(m);
		method_setImplementation(m, (IMP)isMiniaturized);
	});
}

static void orderOut(NSWindow *w) {
	hookIsMiniaturized();
	hiddenWindow = w;
	// Gio looks whether the window is minimized when it draws.
	[w.contentView.layer setNeedsDisplay];
	[w.contentView.layer displayIfNeeded];
	[w orderOut:nil];
}

static void cancelHide(void) {
	if (hideObserver != nil) {
		[NSNotificationCenter.defaultCenter removeObserver:hideObserver];
		hideObserver = nil;
	}
}

void gossh_showWindow(CFTypeRef viewRef) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSView *view = (__bridge NSView *)viewRef;
		NSWindow *w = view.window;
		cancelHide();
		hiddenWindow = nil;
		[NSApp unhide:nil];
		[NSApp activateIgnoringOtherApps:YES];
		if (w.miniaturized) {
			[w deminiaturize:nil];
		}
		[w makeKeyAndOrderFront:nil];
		// It was not drawn while it was hidden. This also lets Gio's display
		// link run again.
		[view setNeedsDisplay:YES];
	});
}

void gossh_hideWindow(CFTypeRef viewRef) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSView *view = (__bridge NSView *)viewRef;
		NSWindow *w = view.window;
		if ((w.styleMask & NSWindowStyleMaskFullScreen) == 0) {
			orderOut(w);
			return;
		}
		// Hiding a full-screen window leaves its space behind, empty.
		cancelHide();
		hideObserver = [NSNotificationCenter.defaultCenter
			addObserverForName:NSWindowDidExitFullScreenNotification
			            object:w
			             queue:nil
			        usingBlock:^(NSNotification *note) {
				cancelHide();
				orderOut(w);
			}];
		[w toggleFullScreen:nil];
	});
}
