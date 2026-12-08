/*
 * Native fixture-only fault injection. No disk filling. Intercept writes only
 * to an incremental AOF beneath this test's explicitly supplied directory,
 * and only while its private marker exists. Never preload in production.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/syscall.h>
#include <unistd.h>

ssize_t write(int fd, const void *buffer, size_t size) {
    const char *root = getenv("OPENFLARE_TEST_AOF_ROOT");
    const char *marker = getenv("OPENFLARE_TEST_ENOSPC_MARKER");
    if (root && marker && size > 0) {
        char proc[64], path[PATH_MAX];
        int n = snprintf(proc, sizeof(proc), "/proc/self/fd/%d", fd);
        if (n > 0 && (size_t)n < sizeof(proc)) {
            ssize_t len = readlink(proc, path, sizeof(path) - 1);
            if (len > 0) {
                path[len] = '\0';
                const size_t prefix = strlen(root);
                const char suffix[] = ".incr.aof";
                if ((size_t)len > prefix + sizeof("/appendonlydir/") &&
                    !strncmp(path, root, prefix) &&
                    !strncmp(path + prefix, "/appendonlydir/", sizeof("/appendonlydir/") - 1) &&
                    (size_t)len >= sizeof(suffix) - 1 &&
                    !strcmp(path + len - (sizeof(suffix) - 1), suffix) &&
                    access(marker, F_OK) == 0) {
                    errno = ENOSPC;
                    return -1;
                }
            }
        }
    }
    return syscall(SYS_write, fd, buffer, size);
}
