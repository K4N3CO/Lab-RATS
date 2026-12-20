//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices -framework ImageIO -ldl
#include <CoreGraphics/CoreGraphics.h>
#include <ApplicationServices/ApplicationServices.h>
#include <ImageIO/ImageIO.h>
#include <dlfcn.h>
#include <stdlib.h>
#include <unistd.h>
#include <pthread.h>
#include <sys/time.h>

#define C2_EVENT_TAG 0x4C414252

static uint64_t get_timestamp_ms(void) {
    struct timeval tv;
    gettimeofday(&tv, NULL);
    return ((uint64_t)tv.tv_sec * 1000) + ((uint64_t)tv.tv_usec / 1000);
}

static volatile uint64_t g_last_c2_scroll_time = 0;

static void macos_click(int px, int py) {
    CGRect bounds = CGDisplayBounds(CGMainDisplayID());
    CGPoint pt = CGPointMake(bounds.size.width * (double)px / 100.0, bounds.size.height * (double)py / 100.0);

    CGWarpMouseCursorPosition(pt);
    usleep(10000);

    CGEventRef move = CGEventCreateMouseEvent(NULL, kCGEventMouseMoved, pt, kCGMouseButtonLeft);
    CGEventRef down = CGEventCreateMouseEvent(NULL, kCGEventLeftMouseDown, pt, kCGMouseButtonLeft);
    CGEventRef up   = CGEventCreateMouseEvent(NULL, kCGEventLeftMouseUp, pt, kCGMouseButtonLeft);

    if (move) {
        CGEventSetIntegerValueField(move, kCGEventSourceUserData, C2_EVENT_TAG);
        CGEventPost(kCGHIDEventTap, move);
        CFRelease(move);
    }
    usleep(15000);
    if (down) {
        CGEventSetIntegerValueField(down, kCGEventSourceUserData, C2_EVENT_TAG);
        CGEventPost(kCGHIDEventTap, down);
        CFRelease(down);
    }
    usleep(25000);
    if (up) {
        CGEventSetIntegerValueField(up, kCGEventSourceUserData, C2_EVENT_TAG);
        CGEventPost(kCGHIDEventTap, up);
        CFRelease(up);
    }
}

static void macos_right_click(int px, int py) {
    CGRect bounds = CGDisplayBounds(CGMainDisplayID());
    CGPoint pt = CGPointMake(bounds.size.width * (double)px / 100.0, bounds.size.height * (double)py / 100.0);

    CGWarpMouseCursorPosition(pt);
    usleep(10000);

    CGEventRef move = CGEventCreateMouseEvent(NULL, kCGEventMouseMoved, pt, kCGMouseButtonRight);
    CGEventRef down = CGEventCreateMouseEvent(NULL, kCGEventRightMouseDown, pt, kCGMouseButtonRight);
    CGEventRef up   = CGEventCreateMouseEvent(NULL, kCGEventRightMouseUp, pt, kCGMouseButtonRight);

    if (move) {
        CGEventSetIntegerValueField(move, kCGEventSourceUserData, C2_EVENT_TAG);
        CGEventPost(kCGHIDEventTap, move);
        CFRelease(move);
    }
    usleep(15000);
    if (down) {
        CGEventSetIntegerValueField(down, kCGEventSourceUserData, C2_EVENT_TAG);
        CGEventPost(kCGHIDEventTap, down);
        CFRelease(down);
    }
    usleep(25000);
    if (up) {
        CGEventSetIntegerValueField(up, kCGEventSourceUserData, C2_EVENT_TAG);
        CGEventPost(kCGHIDEventTap, up);
        CFRelease(up);
    }
}

static void macos_move(int dx, int dy) {
    CGEventRef event = CGEventCreate(NULL);
    if (event) {
        CGPoint loc = CGEventGetLocation(event);
        CGPoint newPt = CGPointMake(loc.x + ((double)dx * 3.5), loc.y + ((double)dy * 3.5));
        CFRelease(event);
        CGEventRef move = CGEventCreateMouseEvent(NULL, kCGEventMouseMoved, newPt, kCGMouseButtonLeft);
        if (move) {
            CGEventSetIntegerValueField(move, kCGEventSourceUserData, C2_EVENT_TAG);
            CGEventPost(kCGSessionEventTap, move);
            CGEventPost(kCGHIDEventTap, move);
            CFRelease(move);
        }
    }
}

static void macos_scroll(int dy) {
    g_last_c2_scroll_time = get_timestamp_ms();
    int32_t units = (int32_t)(dy * 8);
    CGEventRef scroll = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 1, units);
    if (scroll) {
        CGRect bounds = CGDisplayBounds(CGMainDisplayID());
        CGPoint centerPt = CGPointMake(bounds.size.width / 2.0, bounds.size.height / 2.0);
        CGEventSetLocation(scroll, centerPt);
        CGEventSetIntegerValueField(scroll, kCGEventSourceUserData, C2_EVENT_TAG);
        CGEventPost(kCGHIDEventTap, scroll);
        CFRelease(scroll);
    }
}

typedef CGImageRef (*CGWindowListCreateImageFunc)(CGRect, uint32_t, uint32_t, uint32_t);

static void* capture_mac_screen(size_t* out_len) {
    CGRect bounds = CGDisplayBounds(CGMainDisplayID());
    CGWindowListCreateImageFunc fn = (CGWindowListCreateImageFunc)dlsym(RTLD_DEFAULT, "CGWindowListCreateImage");
    if (!fn) return NULL;

    CGImageRef image = fn(bounds, 1, 0, 0);
    if (!image) {
        image = fn(CGRectNull, 1, 0, 0);
    }
    if (!image) return NULL;

    CFMutableDataRef data = CFDataCreateMutable(kCFAllocatorDefault, 0);
    CGImageDestinationRef dest = CGImageDestinationCreateWithData(data, CFSTR("public.jpeg"), 1, NULL);
    if (!dest) {
        CFRelease(data);
        CFRelease(image);
        return NULL;
    }

    CGImageDestinationAddImage(dest, image, NULL);
    bool ok = CGImageDestinationFinalize(dest);

    CFRelease(dest);
    CFRelease(image);

    if (!ok) {
        CFRelease(data);
        return NULL;
    }

    *out_len = CFDataGetLength(data);
    void* buffer = malloc(*out_len);
    if (buffer) {
        CFDataGetBytes(data, CFRangeMake(0, *out_len), (UInt8*)buffer);
    }
    CFRelease(data);
    return buffer;
}

typedef int (*DisplayServicesSetBrightnessFunc)(CGDirectDisplayID display, float brightness);

static void macos_set_brightness(float b) {
    void* handle = dlopen("/System/Library/PrivateFrameworks/DisplayServices.framework/DisplayServices", RTLD_LAZY);
    if (!handle) {
        handle = dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", RTLD_LAZY);
    }
    if (handle) {
        DisplayServicesSetBrightnessFunc fn = (DisplayServicesSetBrightnessFunc)dlsym(handle, "DisplayServicesSetBrightness");
        if (fn) {
            fn(CGMainDisplayID(), b);
        }
        dlclose(handle);
    }
}

static pthread_t g_warp_thread;
static pthread_t g_tap_thread;
static volatile int g_blackout_active = 0;
static CFMachPortRef g_blackout_tap = NULL;

static CGEventRef blackout_event_tap_callback(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void* refcon) {
    if (g_blackout_active) {
        if (type == kCGEventScrollWheel) {
            return event;
        }
        int64_t tag = CGEventGetIntegerValueField(event, kCGEventSourceUserData);
        if (tag == C2_EVENT_TAG) {
            return event;
        }
        return NULL;
    }
    return event;
}

static void* blackout_run_loop(void* arg) {
    CGEventMask mask = CGEventMaskBit(kCGEventKeyDown) |
                       CGEventMaskBit(kCGEventKeyUp) |
                       CGEventMaskBit(kCGEventFlagsChanged) |
                       CGEventMaskBit(kCGEventLeftMouseDown) |
                       CGEventMaskBit(kCGEventLeftMouseUp) |
                       CGEventMaskBit(kCGEventRightMouseDown) |
                       CGEventMaskBit(kCGEventRightMouseUp) |
                       CGEventMaskBit(kCGEventScrollWheel);

    g_blackout_tap = CGEventTapCreate(kCGHIDEventTap, kCGHeadInsertEventTap, kCGEventTapOptionDefault, mask, blackout_event_tap_callback, NULL);
    if (!g_blackout_tap) {
        g_blackout_tap = CGEventTapCreate(kCGSessionEventTap, kCGHeadInsertEventTap, kCGEventTapOptionDefault, mask, blackout_event_tap_callback, NULL);
    }
    if (g_blackout_tap) {
        CFRunLoopSourceRef source = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, g_blackout_tap, 0);
        CFRunLoopAddSource(CFRunLoopGetCurrent(), source, kCFRunLoopCommonModes);
        CGEventTapEnable(g_blackout_tap, true);
        CFRunLoopRun();
    }
    return NULL;
}

static void* warp_mouse_loop(void* arg) {
    while (g_blackout_active) {
        CGWarpMouseCursorPosition(CGPointMake(0, 0));
        usleep(10000);
    }
    return NULL;
}

static void macos_blackout_enable(int enable) {
    if (enable) {
        g_blackout_active = 1;
        macos_set_brightness(0.0f);
        CGDisplayHideCursor(CGMainDisplayID());
        pthread_create(&g_warp_thread, NULL, warp_mouse_loop, NULL);
        if (!g_blackout_tap) {
            pthread_create(&g_tap_thread, NULL, blackout_run_loop, NULL);
        } else {
            CGEventTapEnable(g_blackout_tap, true);
        }
    } else {
        g_blackout_active = 0;
        if (g_blackout_tap) {
            CGEventTapEnable(g_blackout_tap, false);
        }
        CGDisplayShowCursor(CGMainDisplayID());
        macos_set_brightness(1.0f);
    }
}
*/
import "C"

func dispatchNativeMacClick(px, py int) {
	C.macos_click(C.int(px), C.int(py))
}

func dispatchNativeMacRightClick(px, py int) {
	C.macos_right_click(C.int(px), C.int(py))
}

func dispatchNativeMacMove(dx, dy int) {
	C.macos_move(C.int(dx), C.int(dy))
}

func dispatchNativeMacScroll(dy int) {
	C.macos_scroll(C.int(dy))
}

func captureNativeMacScreen() []byte {
	var length C.size_t
	ptr := C.capture_mac_screen(&length)
	if ptr == nil || length == 0 {
		return nil
	}
	defer C.free(ptr)
	return C.GoBytes(ptr, C.int(length))
}

func enableMacBlackout(enable bool) {
	if enable {
		C.macos_blackout_enable(1)
	} else {
		C.macos_blackout_enable(0)
	}
}
