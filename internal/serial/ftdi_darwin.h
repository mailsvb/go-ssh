#include <stdint.h>

typedef struct {
	uint64_t entry; // registry entry ID of the USB interface
	uint16_t vid, pid;
	uint8_t itf;
	char serial[256], product[256], vendor[256];
} gossh_ftdi_info;

typedef struct {
	void *itf; // IOUSBInterfaceInterface300 **
	uint8_t in, out;
	uint16_t packet;  // size of a packet from the device
	uint16_t channel; // port of the chip, from 1
	uint16_t version; // bcdDevice
} gossh_ftdi;

// All functions but gossh_ftdi_list return an IOReturn.
int gossh_ftdi_list(gossh_ftdi_info *out, int max);
int gossh_ftdi_open(uint64_t entry, gossh_ftdi *d);
int gossh_ftdi_control(gossh_ftdi *d, uint8_t request, uint16_t value, uint16_t index);
int gossh_ftdi_read(gossh_ftdi *d, void *buf, uint32_t *n, uint32_t ms);
int gossh_ftdi_write(gossh_ftdi *d, const void *buf, uint32_t n, uint32_t ms);
void gossh_ftdi_recover(gossh_ftdi *d);
void gossh_ftdi_abort(gossh_ftdi *d);
void gossh_ftdi_close(gossh_ftdi *d);
