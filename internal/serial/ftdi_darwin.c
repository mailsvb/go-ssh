//go:build darwin && !ios

#include "ftdi_darwin.h"

#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/IOCFPlugIn.h>
#include <IOKit/IOKitLib.h>
#include <IOKit/serial/IOSerialKeys.h>
#include <IOKit/usb/IOUSBLib.h>
#include <signal.h>
#include <string.h>

#define ITF(d) ((IOUSBInterfaceInterface300 **)(d)->itf)

// property looks up key at the interface e, or else at its device.
static CFTypeRef property(io_registry_entry_t e, CFStringRef key) {
	return IORegistryEntrySearchCFProperty(e, kIOServicePlane, key, kCFAllocatorDefault,
		kIORegistryIterateRecursively | kIORegistryIterateParents);
}

static int number(io_registry_entry_t e, CFStringRef key) {
	int v = -1;
	CFTypeRef p = property(e, key);
	if (p != NULL) {
		if (CFGetTypeID(p) == CFNumberGetTypeID()) {
			CFNumberGetValue(p, kCFNumberIntType, &v);
		}
		CFRelease(p);
	}
	return v;
}

static void string(io_registry_entry_t e, CFStringRef key, char *out, CFIndex size) {
	out[0] = 0;
	CFTypeRef p = property(e, key);
	if (p != NULL) {
		if (CFGetTypeID(p) == CFStringGetTypeID() &&
			!CFStringGetCString(p, out, size, kCFStringEncodingUTF8)) {
			out[0] = 0;
		}
		CFRelease(p);
	}
}

// hasPort reports whether a driver made a serial port of the interface e.
static int hasPort(io_registry_entry_t e) {
	CFTypeRef p = IORegistryEntrySearchCFProperty(e, kIOServicePlane, CFSTR(kIOCalloutDeviceKey),
		kCFAllocatorDefault, kIORegistryIterateRecursively);
	if (p == NULL) {
		return 0;
	}
	CFRelease(p);
	return 1;
}

int gossh_ftdi_list(gossh_ftdi_info *out, int max) {
	io_iterator_t it = IO_OBJECT_NULL;
	if (IOServiceGetMatchingServices(kIOMainPortDefault, IOServiceMatching("IOUSBHostInterface"), &it) != KERN_SUCCESS) {
		return -1;
	}
	int n = 0;
	io_service_t e;
	while (n < max && (e = IOIteratorNext(it)) != IO_OBJECT_NULL) {
		gossh_ftdi_info *d = &out[n];
		if (number(e, CFSTR("idVendor")) == 0x0403 && number(e, CFSTR("bInterfaceClass")) == 0xff &&
			number(e, CFSTR("bNumEndpoints")) == 2 && !hasPort(e) &&
			IORegistryEntryGetRegistryEntryID(e, &d->entry) == KERN_SUCCESS) {
			d->vid = 0x0403;
			d->pid = number(e, CFSTR("idProduct"));
			d->itf = number(e, CFSTR("bInterfaceNumber"));
			string(e, CFSTR("USB Serial Number"), d->serial, sizeof d->serial);
			string(e, CFSTR("USB Product Name"), d->product, sizeof d->product);
			string(e, CFSTR("USB Vendor Name"), d->vendor, sizeof d->vendor);
			n++;
		}
		IOObjectRelease(e);
	}
	IOObjectRelease(it);
	return n;
}

int gossh_ftdi_open(uint64_t entry, gossh_ftdi *d) {
	memset(d, 0, sizeof *d);
	io_service_t e = IOServiceGetMatchingService(kIOMainPortDefault, IORegistryEntryIDMatching(entry));
	if (e == IO_OBJECT_NULL) {
		return kIOReturnNoDevice;
	}
	IOCFPlugInInterface **plugin = NULL;
	SInt32 score = 0;
	IOReturn r = IOCreatePlugInInterfaceForService(e, kIOUSBInterfaceUserClientTypeID, kIOCFPlugInInterfaceID, &plugin, &score);
	IOObjectRelease(e);
	if (r != kIOReturnSuccess || plugin == NULL) {
		return r != kIOReturnSuccess ? r : kIOReturnNoResources;
	}
	IOUSBInterfaceInterface300 **itf = NULL;
	HRESULT h = (*plugin)->QueryInterface(plugin, CFUUIDGetUUIDBytes(kIOUSBInterfaceInterfaceID300), (LPVOID *)&itf);
	(*plugin)->Release(plugin);
	if (h != S_OK || itf == NULL) {
		return kIOReturnUnsupported;
	}
	r = (*itf)->USBInterfaceOpen(itf);
	if (r != kIOReturnSuccess) {
		(*itf)->Release(itf);
		return r;
	}
	d->itf = itf;

	UInt8 number = 0, pipes = 0;
	(*itf)->GetInterfaceNumber(itf, &number);
	(*itf)->GetDeviceReleaseNumber(itf, &d->version);
	(*itf)->GetNumEndpoints(itf, &pipes);
	d->channel = number + 1;
	for (UInt8 i = 1; i <= pipes; i++) {
		UInt8 direction, endpoint, type, interval;
		UInt16 packet;
		if ((*itf)->GetPipeProperties(itf, i, &direction, &endpoint, &type, &packet, &interval) != kIOReturnSuccess ||
			type != kUSBBulk) {
			continue;
		}
		if (direction == kUSBIn) {
			d->in = i;
			d->packet = packet;
		} else if (direction == kUSBOut) {
			d->out = i;
		}
	}
	if (d->in == 0 || d->out == 0 || d->packet < 8) {
		gossh_ftdi_close(d);
		return kIOReturnUnsupported;
	}
	return kIOReturnSuccess;
}

// A signal that arrives while a thread waits for a transfer aborts the
// transfer (kIOReturnAborted) and may lose its data. The Go runtime sends
// itself signals all the time, to preempt goroutines, so they are held back
// until the transfer is done.
#define WITHOUT_SIGNALS(call) \
	sigset_t all, old; \
	sigfillset(&all); \
	pthread_sigmask(SIG_SETMASK, &all, &old); \
	IOReturn r = (call); \
	pthread_sigmask(SIG_SETMASK, &old, NULL); \
	return r

int gossh_ftdi_control(gossh_ftdi *d, uint8_t request, uint16_t value, uint16_t index) {
	IOUSBDevRequestTO q = {0};
	q.bmRequestType = USBmakebmRequestType(kUSBOut, kUSBVendor, kUSBDevice);
	q.bRequest = request;
	q.wValue = value;
	q.wIndex = index;
	q.noDataTimeout = q.completionTimeout = 1000;
	WITHOUT_SIGNALS((*ITF(d))->ControlRequestTO(ITF(d), 0, &q));
}

int gossh_ftdi_read(gossh_ftdi *d, void *buf, uint32_t *n, uint32_t ms) {
	WITHOUT_SIGNALS((*ITF(d))->ReadPipeTO(ITF(d), d->in, buf, n, ms, ms));
}

int gossh_ftdi_write(gossh_ftdi *d, const void *buf, uint32_t n, uint32_t ms) {
	WITHOUT_SIGNALS((*ITF(d))->WritePipeTO(ITF(d), d->out, (void *)buf, n, ms, ms));
}

// gossh_ftdi_recover makes the device's data readable again after an error.
void gossh_ftdi_recover(gossh_ftdi *d) {
	(*ITF(d))->ClearPipeStallBothEnds(ITF(d), d->in);
}

void gossh_ftdi_abort(gossh_ftdi *d) {
	(*ITF(d))->AbortPipe(ITF(d), d->in);
	(*ITF(d))->AbortPipe(ITF(d), d->out);
}

void gossh_ftdi_close(gossh_ftdi *d) {
	(*ITF(d))->USBInterfaceClose(ITF(d));
	(*ITF(d))->Release(ITF(d));
	d->itf = NULL;
}
