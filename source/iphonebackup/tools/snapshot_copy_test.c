/* Include the REAL pinned, patched CLI. No device/NAS/network is involved.
 * Run via tools/build-native.sh --restore-preserve-only in the musl build root. */
#include <stdio.h>
#define main upstream_backup_main
#include "idevicebackup2.c"
#undef main
#include <fcntl.h>
#include <limits.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

static void t_fail(const char *what)
{
	printf("FAIL: %s\n", what);
	exit(1);
}

static void t_write(const char *path, const char *text)
{
	FILE *f = fopen(path, "wb");
	if (!f || fwrite(text, 1, strlen(text), f) != strlen(text) || fclose(f) != 0) t_fail(path);
}

static void t_expect(const char *path, const char *text)
{
	char got[256] = {0};
	FILE *f = fopen(path, "rb");
	if (!f) t_fail(path);
	size_t n = fread(got, 1, sizeof(got) - 1, f);
	fclose(f);
	if (n != strlen(text) || memcmp(got, text, n) != 0) {
		printf("FAIL: %s holds '%s', expected '%s'\n", path, got, text);
		exit(1);
	}
}

static struct stat t_stat(const char *path)
{
	struct stat st;
	if (lstat(path, &st) != 0) t_fail(path);
	return st;
}

int main(void)
{
	char dir[] = "/tmp/snapshot-copy-XXXXXX";
	char saved[PATH_MAX], current[PATH_MAX], source[PATH_MAX], fresh[PATH_MAX], folder[PATH_MAX], inner[PATH_MAX];
	if (!mkdtemp(dir)) t_fail("mkdtemp");
	snprintf(saved, sizeof(saved), "%s/saved", dir);
	snprintf(current, sizeof(current), "%s/current", dir);
	snprintf(source, sizeof(source), "%s/source", dir);
	snprintf(fresh, sizeof(fresh), "%s/fresh", dir);
	snprintf(folder, sizeof(folder), "%s/folder", dir);
	snprintf(inner, sizeof(inner), "%s/folder/inner", dir);

	/* A destination shared with a saved snapshot is replaced, never rewritten. */
	t_write(saved, "saved snapshot bytes");
	if (link(saved, current) != 0) t_fail("link");
	t_write(source, "new device bytes");
	struct stat before = t_stat(saved);
	if (before.st_nlink != 2) t_fail("link count before copy");
	mb2_copy_file_by_path(source, current);
	t_expect(saved, "saved snapshot bytes");
	t_expect(current, "new device bytes");
	struct stat after = t_stat(saved), replaced = t_stat(current);
	if (after.st_ino != before.st_ino || after.st_size != before.st_size || after.st_mtime != before.st_mtime) t_fail("saved file changed");
	if (after.st_nlink != 1 || replaced.st_ino == before.st_ino || replaced.st_nlink != 1) t_fail("destination still shares the saved inode");

	/* A read-only shared file is replaced the same way. */
	if (unlink(current) != 0 || link(saved, current) != 0 || chmod(saved, 0444) != 0) t_fail("read-only setup");
	mb2_copy_file_by_path(source, current);
	t_expect(saved, "saved snapshot bytes");
	t_expect(current, "new device bytes");
	if ((t_stat(current).st_mode & 0777) != 0444) t_fail("replacement lost the destination mode");

	/* Missing destination is created. */
	mb2_copy_file_by_path(source, fresh);
	t_expect(fresh, "new device bytes");

	/* Copying a file onto another name of itself keeps the content. */
	if (unlink(current) != 0 || link(saved, current) != 0) t_fail("alias setup");
	mb2_copy_file_by_path(saved, current);
	t_expect(saved, "saved snapshot bytes");
	t_expect(current, "saved snapshot bytes");
	if (t_stat(saved).st_nlink != 1) t_fail("alias copy kept the shared inode");

	/* A directory in the way is left alone, with its content. */
	if (mkdir(folder, 0755) != 0) t_fail("mkdir");
	t_write(inner, "kept");
	mb2_copy_file_by_path(source, folder);
	if (!S_ISDIR(t_stat(folder).st_mode)) t_fail("directory was replaced");
	t_expect(inner, "kept");

	/* Directory copies go through the same replacement. */
	char tree[PATH_MAX], tree_file[PATH_MAX], target[PATH_MAX], target_file[PATH_MAX], keep[PATH_MAX];
	snprintf(tree, sizeof(tree), "%s/tree", dir);
	snprintf(tree_file, sizeof(tree_file), "%s/tree/item", dir);
	snprintf(target, sizeof(target), "%s/target", dir);
	snprintf(target_file, sizeof(target_file), "%s/target/item", dir);
	snprintf(keep, sizeof(keep), "%s/keep", dir);
	if (mkdir(tree, 0755) != 0 || mkdir(target, 0755) != 0) t_fail("tree setup");
	t_write(tree_file, "tree bytes");
	t_write(keep, "older tree bytes");
	if (link(keep, target_file) != 0) t_fail("tree link");
	mb2_copy_directory_by_path(tree, target);
	t_expect(keep, "older tree bytes");
	t_expect(target_file, "tree bytes");

	chmod(saved, 0644);
	unlink(saved); unlink(current); unlink(source); unlink(fresh); unlink(inner); rmdir(folder);
	unlink(tree_file); unlink(target_file); unlink(keep); rmdir(tree); rmdir(target);
	if (rmdir(dir) != 0) t_fail("cleanup");
	puts("PASS: copies replace the destination name; shared saved files keep their bytes.");
	return 0;
}
