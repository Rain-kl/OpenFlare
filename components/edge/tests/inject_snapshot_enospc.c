/* Fixture-only ENOSPC for fsync of temporary files in one test state directory. */
#define _GNU_SOURCE
#include <errno.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/syscall.h>
#include <unistd.h>

int fsync(int fd) {
    const char *root = getenv("OPENFLARE_TEST_SNAPSHOT_ROOT");
    const char *marker = getenv("OPENFLARE_TEST_SNAPSHOT_ENOSPC");
    if (root && marker && access(marker, F_OK) == 0) {
        char proc[64], path[PATH_MAX];
        int n = snprintf(proc, sizeof(proc), "/proc/self/fd/%d", fd);
        if (n > 0 && (size_t)n < sizeof(proc)) {
            ssize_t len = readlink(proc, path, sizeof(path) - 1);
            if (len >= 0) {
                path[len] = '\0';
                size_t prefix = strlen(root);
                const char *filename = strrchr(path, '/');
                const char *scope = getenv("OPENFLARE_TEST_SNAPSHOT_SCOPE");
                if (strncmp(path, root, prefix) == 0 && path[prefix] == '/' &&
                    (!scope || strcmp(scope, "offline-tls") != 0 ||
                     strncmp(path + prefix + 1, "offline-tls/", 12) == 0) &&
                    filename != NULL && strncmp(filename + 1, ".tmp", 4) == 0) {
                    errno = ENOSPC;
                    return -1;
                }
            }
        }
    }
    return (int)syscall(SYS_fsync, fd);
}
