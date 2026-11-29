# Archive test fixtures

The smallest archives the 7z and RAR tests need (`../sevenzip/sevenzip.test.ts`).
tar, tar.gz and zip fixtures are built in the tests themselves.

## 7z (made here)

Made with p7zip 17.05 (`7z`) and macOS `bsdtar` (libarchive 3.x), nothing
installed for it, from three small files:

```sh
mkdir sub && printf 'alpha\n' > a.txt && printf 'bravo bravo bravo\n' > sub/b.txt
printf 'charlie %.0s' $(seq 1 200) > c.txt && ln -s a.txt link-to-a
touch -h -t 202001020304.05 a.txt sub/b.txt c.txt sub link-to-a

7z a -bd -ms=off -m0=lzma2 -mx=1 plain.7z a.txt sub/b.txt      # not solid
7z a -bd -ms=on -mx=5 solid.7z a.txt sub/b.txt c.txt            # one solid block
7z a -bd -pSECRET encrypted.7z a.txt                            # data encrypted, names not
7z a -bd -pSECRET -mhe=on encrypted-names.7z a.txt              # names encrypted too
bsdtar --format 7zip -cf link.7z a.txt link-to-a                # a symbolic link (p7zip on macOS doesn't keep one)
```

`huge-dictionary.7z` is `a.txt` stored with an uncompressed header, then its
LZMA2 dictionary property patched to 1 GiB (and both header CRCs fixed), so
the decoder asks for more memory than the viewer allows:

```sh
7z a -bd -ms=off -m0=lzma2 -mx=1 -mhc=off big.7z a.txt
python3 - big.7z huge-dictionary.7z <<'EOF'
import sys, struct, zlib
b = bytearray(open(sys.argv[1], 'rb').read())
off, size = struct.unpack_from('<QQ', b, 12)
h = 32 + off
hdr = b[h:h + size]
i = hdr.find(b'\x21\x01')   # LZMA2 coder id, 1 byte of properties
hdr[i + 2] = 36             # dictionary 2 << 29 = 1 GiB
b[h:h + size] = hdr
struct.pack_into('<I', b, 28, zlib.crc32(bytes(hdr)))
struct.pack_into('<I', b, 8, zlib.crc32(bytes(b[12:32])))
open(sys.argv[2], 'wb').write(b)
EOF
```

## RAR (from libarchive)

No RAR archiver is used here (RAR creation is proprietary). These are
libarchive's own test archives, decoded from the `.uu` files in
https://github.com/libarchive/libarchive/tree/518a93d291f17d886a9c5fcbf33162c46232075a/libarchive/test
and renamed with a `libarchive-` prefix:

| File | Upstream | What it covers |
| --- | --- | --- |
| `libarchive-rar5_stored.rar` | `test_read_format_rar5_stored.rar.uu` | RAR 5, stored |
| `libarchive-rar.rar` | `test_read_format_rar.rar.uu` | RAR 4: file, folder, symbolic link |
| `libarchive-rar5_hardlink.rar` | `test_read_format_rar5_hardlink.rar.uu` | RAR 5 hard link |
| `libarchive-rar5_symlink.rar` | `test_read_format_rar5_symlink.rar.uu` | RAR 5 symbolic links |
| `libarchive-rar5_multiple_files_solid.rar` | `test_read_format_rar5_multiple_files_solid.rar.uu` | RAR 5 solid |
| `libarchive-rar5_encrypted.rar` | `test_read_format_rar5_encrypted.rar.uu` | RAR 5, some entries encrypted |
| `libarchive-rar_encryption_header.rar` | `test_read_format_rar_encryption_header.rar.uu` | RAR 4, encrypted headers |

libarchive's `COPYING`: "The libarchive distribution as a whole is Copyright
by Tim Kientzle and is subject to the copyright notice reproduced at the
bottom of this file", which is:

```
Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions
are met:
1. Redistributions of source code must retain the above copyright
   notice, this list of conditions and the following disclaimer
   in this position and unchanged.
2. Redistributions in binary form must reproduce the above copyright
   notice, this list of conditions and the following disclaimer in the
   documentation and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE AUTHOR(S) ``AS IS'' AND ANY EXPRESS OR
IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES
OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED.
IN NO EVENT SHALL THE AUTHOR(S) BE LIABLE FOR ANY DIRECT, INDIRECT,
INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT
NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF
THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```
