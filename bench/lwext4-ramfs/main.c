/* SPDX-License-Identifier: MIT
/*
 * Filesystem benchmark using lwext4 over a genuine RAM-backed block device.
 *
 * The ext4 implementation performs filesystem block allocation, inode and
 * directory updates, extents, journaling and block-cache work. The backing
 * medium is a bounded byte array accessed only through the block-device
 * sector callbacks in lwext4's blockdev-template example.
 */
#define _POSIX_C_SOURCE 200809L

#include "my_blockdev.h"
#include "ram_storage.h"

#include <ext4.h>
#include <ext4_mkfs.h>
#include <ext4_errno.h>

#include <errno.h>
#include <inttypes.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#define MOUNT_POINT "/"
#define DEVICE_NAME "ram-ext4"
#define SMALL_SIZE (4u * 1024u)
#define LARGE_SIZE (1024u * 1024u)
#define SMALL_ITERATIONS 2000u
#define LARGE_ITERATIONS 200u
#define DIRECTORY_ENTRIES 100u

static struct ext4_fs filesystem;

static void check(int result, const char *operation)
{
	if (result != EOK) {
		fprintf(stderr, "lwext4 %s failed: %d\n", operation, result);
		exit(EXIT_FAILURE);
	}
}

static uint64_t now_ns(void)
{
	struct timespec ts;
	if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) {
		perror("clock_gettime");
		exit(EXIT_FAILURE);
	}
	return (uint64_t)ts.tv_sec * 1000000000ull + (uint64_t)ts.tv_nsec;
}

static void write_file(const char *path, const void *data, size_t size)
{
	ext4_file file;
	size_t written = 0;
	check(ext4_fopen(&file, path, "wb"), "open for write");
	check(ext4_fwrite(&file, data, size, &written), "write");
	check(ext4_fclose(&file), "close after write");
	if (written != size) {
		fprintf(stderr, "short ext4 write: %zu of %zu\n", written, size);
		exit(EXIT_FAILURE);
	}
}

static void read_file(const char *path, void *data, size_t size)
{
	ext4_file file;
	size_t read_count = 0;
	check(ext4_fopen(&file, path, "rb"), "open for read");
	check(ext4_fread(&file, data, size, &read_count), "read");
	check(ext4_fclose(&file), "close after read");
	if (read_count != size) {
		fprintf(stderr, "short ext4 read: %zu of %zu\n", read_count, size);
		exit(EXIT_FAILURE);
	}
}

static void report(const char *operation, const char *size,
		   uint64_t elapsed, unsigned iterations, size_t bytes)
{
	double ns_per_op = (double)elapsed / (double)iterations;
	double mib_per_second = bytes == 0 ? 0.0 :
		((double)bytes * (double)iterations / (double)elapsed) *
		(1000000000.0 / (1024.0 * 1024.0));
	printf("lwext4-ramfs %-12s %-5s %10.1f ns/op %10.1f MiB/s\n",
	       operation, size, ns_per_op, mib_per_second);
}

static void benchmark_write(const char *size_name, size_t size,
			    unsigned iterations, const char *path,
			    const unsigned char *payload)
{
	uint64_t start = now_ns();
	for (unsigned i = 0; i < iterations; ++i)
		write_file(path, payload, size);
	report("write", size_name, now_ns() - start, iterations, size);
}

static void benchmark_read(const char *size_name, size_t size,
			   unsigned iterations, const char *path,
			   unsigned char *buffer)
{
	uint64_t start = now_ns();
	for (unsigned i = 0; i < iterations; ++i)
		read_file(path, buffer, size);
	report("read", size_name, now_ns() - start, iterations, size);
}

static void benchmark_exists(const char *size_name, const char *path,
			     unsigned iterations)
{
	uint64_t start = now_ns();
	for (unsigned i = 0; i < iterations; ++i)
		check(ext4_inode_exist(path, EXT4_DE_REG_FILE), "inode lookup");
	report("inode-lookup", size_name, now_ns() - start, iterations, 0);
}

static void benchmark_list(unsigned iterations)
{
	uint64_t start = now_ns();
	for (unsigned i = 0; i < iterations; ++i) {
		ext4_dir dir;
		const ext4_direntry *entry;
		unsigned count = 0;
		check(ext4_dir_open(&dir, "/bench/list"), "open directory");
		while ((entry = ext4_dir_entry_next(&dir)) != NULL) {
			(void)entry;
			++count;
		}
		check(ext4_dir_close(&dir), "close directory");
		if (count < DIRECTORY_ENTRIES + 2u) {
			fprintf(stderr, "directory entry count %u is too small\n", count);
			exit(EXIT_FAILURE);
		}
	}
	report("list-100", "n/a", now_ns() - start, iterations, 0);
}

int main(void)
{
	struct ext4_mkfs_info mkfs;
	struct ext4_blockdev *blockdev = my_blockdev_get();
	unsigned char *small = calloc(1, SMALL_SIZE);
	unsigned char *large = calloc(1, LARGE_SIZE);
	unsigned char *read_buffer = malloc(LARGE_SIZE);
	if (!small || !large || !read_buffer) {
		fprintf(stderr, "payload allocation failed\n");
		return EXIT_FAILURE;
	}
	for (size_t i = 0; i < LARGE_SIZE; ++i)
		large[i] = (unsigned char)(i * 31u + 7u);
	memcpy(small, large, SMALL_SIZE);

	memset(&mkfs, 0, sizeof(mkfs));
	mkfs.block_size = 4096;
	mkfs.journal = true;
	mkfs.label = "lwext4-ramfs";
	check(ext4_mkfs(&filesystem, blockdev, &mkfs, F_SET_EXT4), "mkfs");
	check(ext4_device_register(blockdev, DEVICE_NAME), "register device");
	check(ext4_mount(DEVICE_NAME, MOUNT_POINT, false), "mount");
	check(ext4_recover(MOUNT_POINT), "journal recovery");
	check(ext4_journal_start(MOUNT_POINT), "journal start");
	check(ext4_dir_mk("/bench"), "create benchmark directory");
	check(ext4_dir_mk("/bench/list"), "create listing directory");

	for (unsigned i = 0; i < DIRECTORY_ENTRIES; ++i) {
		char path[64];
		snprintf(path, sizeof(path), "/bench/list/file-%03u", i);
		write_file(path, "x", 1);
	}

	write_file("/bench/small.bin", small, SMALL_SIZE);
	write_file("/bench/large.bin", large, LARGE_SIZE);

	benchmark_write("4KiB", SMALL_SIZE, SMALL_ITERATIONS,
			"/bench/write-small.bin", small);
	benchmark_write("1MiB", LARGE_SIZE, LARGE_ITERATIONS,
			"/bench/write-large.bin", large);
	benchmark_read("4KiB", SMALL_SIZE, SMALL_ITERATIONS,
		       "/bench/small.bin", read_buffer);
	benchmark_read("1MiB", LARGE_SIZE, LARGE_ITERATIONS,
		       "/bench/large.bin", read_buffer);
	benchmark_exists("4KiB", "/bench/small.bin", SMALL_ITERATIONS);
	benchmark_exists("1MiB", "/bench/large.bin", SMALL_ITERATIONS);
	benchmark_list(SMALL_ITERATIONS);

	check(ext4_journal_stop(MOUNT_POINT), "journal stop");
	check(ext4_umount(MOUNT_POINT), "unmount");
	check(ext4_device_unregister(DEVICE_NAME), "unregister device");

	free(read_buffer);
	free(large);
	free(small);
	return EXIT_SUCCESS;
}
