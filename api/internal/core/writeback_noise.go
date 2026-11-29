package core

import (
	"regexp"
	"strings"
)

// The one list of names operating systems and apps write without anyone
// meaning to (docs/transforms.md, "Write-backs", noise). WebDAV drops the
// macOS ones everywhere; write-backs never record any of them.

// MacNoise reports macOS bookkeeping: AppleDouble companions (._name, where
// Finder keeps extended attributes on volumes without them), folder view
// settings, and Spotlight, Trash and fsevents stores.
func MacNoise(name string) bool {
	if strings.HasPrefix(name, "._") {
		return true
	}
	switch name {
	case ".DS_Store", ".localized", ".Spotlight-V100", ".Trashes", ".fseventsd",
		".metadata_never_index", ".metadata_never_index_unless_rootfs", ".metadata_direct_scope_only",
		".ql_disablethumbnails", ".ql_disablecache", ".com.apple.timemachine.donotpresent", ".VolumeIcon.icns":
		return true
	}
	return false
}

// WriteBackJunk reports a name no write-back ever records or holds: the
// macOS bookkeeping above plus what Windows, Linux desktops and network
// file systems leave behind.
func WriteBackJunk(name string) bool {
	if MacNoise(name) {
		return true
	}
	switch strings.ToLower(name) {
	case "thumbs.db", "ehthumbs.db", "ehthumbs_vista.db", "desktop.ini", "$recycle.bin", "system volume information",
		".temporaryitems", ".documentrevisions-v100", ".apdisk", "icon\r", ".directory", ".trash", ".trash-1000":
		return true
	}
	return strings.HasPrefix(name, ".nfs") || strings.HasPrefix(name, ".fuse_hidden") || strings.HasPrefix(name, ".Trash-")
}

// macSafeSave matches the temporary names sandboxed macOS apps save through
// ("name.sb-1a2b3c4d-AbCdEf") before renaming over the original.
var macSafeSave = regexp.MustCompile(`\.sb-[0-9a-f]{8}-[A-Za-z0-9]{6}$`)

// macSafeSaveFolder matches the folder macOS's file coordination saves
// through on volumes without a better place ("(A Document Being Saved By
// TextEdit)", "(A Document Being Saved By Pages 2)"): a new folder beside
// the document, the new bytes written inside, renamed over the original,
// the folder deleted.
var macSafeSaveFolder = regexp.MustCompile(`^\(A Document Being Saved By .+\)$`)

// MacSafeSaveFolder reports that folder's name. Over WebDAV it is held like
// a temporary file, and so is everything written inside it.
func MacSafeSaveFolder(name string) bool { return macSafeSaveFolder.MatchString(name) }

// WriteBackTemp reports a temporary name an app writes before renaming it
// over the real file, or a lock file it keeps beside one: Office's ~$name
// and ~WRL1234.tmp, LibreOffice's .~lock.name#, editors' swap and backup
// files, partial downloads, GTK and macOS safe saves. Over WebDAV such a
// name is held for its writer (so the rename that follows can be
// recorded as one write of the real name) and never recorded itself.
func WriteBackTemp(name string) bool {
	lower := strings.ToLower(name)
	switch {
	case strings.HasPrefix(name, "~$"), strings.HasPrefix(name, ".~lock."), strings.HasPrefix(name, ".goutputstream-"),
		strings.HasPrefix(name, ".dat.nosync"), strings.HasPrefix(name, ".#"),
		strings.HasPrefix(name, "#") && strings.HasSuffix(name, "#"), strings.HasSuffix(name, "~"):
		return true
	}
	for _, ext := range []string{".tmp", ".temp", ".swp", ".swo", ".swx", ".crdownload", ".part", ".partial"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return macSafeSave.MatchString(name) || MacSafeSaveFolder(name)
}
