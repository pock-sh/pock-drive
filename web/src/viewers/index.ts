import { createViewerRegistry } from './registry'
import archive, { archiveContents } from './defs/archive'
import audio from './defs/audio'
import csv from './defs/csv'
import database from './defs/database'
import derivedImage from './defs/derivedImage'
import extracted from './defs/extracted'
import image from './defs/image'
import markdown from './defs/markdown'
import modelGltf from './defs/modelGltf'
import modelNative from './defs/modelNative'
import pdf from './defs/pdf'
import pointcloud from './defs/pointcloud'
import project from './defs/project'
import text from './defs/text'
import video from './defs/video'

// Every file viewer the drive has, in one list (docs/viewers.md). To add one:
// write its component, add a definition in defs/, and add it here. Ties in
// priority go to the earlier entry.

export const viewers = createViewerRegistry()

for (const def of [
  // Content-specific: what a file's bytes say it is.
  project,
  // The built-ins: exactly one of these matches a file (defs/builtinKind.ts).
  database,
  derivedImage,
  markdown,
  csv,
  modelGltf,
  modelNative,
  pointcloud,
  image,
  pdf,
  video,
  audio,
  text,
  extracted,
  // Zip archives (their own matcher; formats built on zip only offer it second).
  archive,
  archiveContents,
]) {
  viewers.register(def)
}
