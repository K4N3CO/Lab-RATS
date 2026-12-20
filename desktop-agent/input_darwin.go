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

static void macos_click(int px, int py) {
    CGRect bounds = CGDisplayBounds(CGMainDisplayID());
    CGPoint pt = CGPointMake(bounds.size.width * (double)px / 100.0, bounds.size.height * (double)py / 100.0);

    CGWarpMouseCursorPosition(pt);
    usleep(10000);

    CGEventRef move = CGEventCreateMouseEvent(NULL, kCGEventMouseMoved, pt, kCGMouseButtonLeft);
    CGEventRef down = CGEventCreateMouseEvent(NULL, kCGEventLeftMouseDown, pt, kCGMouseButtonLeft);
    CGEventRef up   = CGEventCreateMouseEvent(NULL, kCGEventLeftMouseUp, pt, kCGMouseButtonLeft);

    if (move) {
        CGEventPost(kCGHIDEventTap, move);
        CFRelease(move);
    }
    usleep(15000);
    if (down) {
        CGEventPost(kCGHIDEventTap, down);
        CFRelease(down);
    }
    usleep(25000);
    if (up) {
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
        CGEventPost(kCGHIDEventTap, move);
        CFRelease(move);
    }
    usleep(15000);
    if (down) {
        CGEventPost(kCGHIDEventTap, down);
        CFRelease(down);
    }
    usleep(25000);
    if (up) {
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
            CGEventPost(kCGSessionEventTap, move);
            CGEventPost(kCGHIDEventTap, move);
            CFRelease(move);
        }
    }
}

static void macos_scroll(int dy) {
    int32_t units = (int32_t)(dy * 4);
    CGEventRef scroll = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 1, units);
    if (scroll) {
        CGEventPost(kCGSessionEventTap, scroll);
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
