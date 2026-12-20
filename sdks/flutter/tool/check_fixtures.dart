// 校验 Dart 校验器与 Go/TS 共享夹具结果一致。
import 'dart:convert';
import 'dart:io';

import '../lib/src/validator.dart';

Directory findRoot() {
  var dir = File.fromUri(Platform.script).parent;
  for (var i = 0; i < 8; i++) {
    if (File('${dir.path}/packages/fixtures/v1/manifest.json').existsSync()) return dir;
    dir = dir.parent;
  }
  throw StateError('repository root not found from ${Platform.script}');
}

void main() {
  final root = findRoot();
  final base = '${root.path}/packages/fixtures/v1';
  final manifest = jsonDecode(File('$base/manifest.json').readAsStringSync()) as Map<String, dynamic>;
  final now = DateTime.parse(manifest['now'] as String).toUtc();
  var failures = 0;
  final fixtures = (manifest['fixtures'] as List).cast<Map<String, dynamic>>();
  for (final fx in fixtures) {
    final name = fx['name'] as String;
    final body = File('$base/${fx['file']}').readAsStringSync();
    final expect = (fx['expect'] as Map).cast<String, dynamic>();
    final v = PulseValidator(
      project: fx['project'] as String,
      source: fx['source'] as String,
      now: now,
      disabled: ((fx['disabled'] as List?) ?? const []).cast<String>(),
      deletedSubjects: ((fx['deleted_subjects'] as List?) ?? const []).cast<String>(),
    );
    final env = v.parseEnvelope(body);
    if ((expect['http_status'] as int) >= 400) {
      if (env.error == null) {
        stderr.writeln('FAIL $name: expected envelope error ${expect['code']}');
        failures++;
        continue;
      }
      final e = env.error!;
      if (e.status != expect['http_status']) {
        stderr.writeln('FAIL $name: status ${e.status} != ${expect['http_status']}');
        failures++;
      }
      if (expect['code'] != null && e.code != expect['code']) {
        stderr.writeln('FAIL $name: code ${e.code} != ${expect['code']}');
        failures++;
      }
      if (expect['field'] != null && e.field != expect['field']) {
        stderr.writeln('FAIL $name: field ${e.field} != ${expect['field']}');
        failures++;
      }
      continue;
    }
    if (env.error != null) {
      stderr.writeln('FAIL $name: unexpected envelope error ${env.error}');
      failures++;
      continue;
    }
    final res = v.validateEvents(env.batch!);
    if (res.accepted != expect['accepted'] || res.duplicated != expect['duplicated'] || res.rejected != expect['rejected']) {
      stderr.writeln('FAIL $name: counts ${res.accepted}/${res.duplicated}/${res.rejected} != ${expect['accepted']}/${expect['duplicated']}/${expect['rejected']}');
      failures++;
    }
    final wanted = (expect['results'] as List).cast<Map<String, dynamic>>();
    if (res.results.length != wanted.length) {
      stderr.writeln('FAIL $name: results length ${res.results.length} != ${wanted.length}');
      failures++;
      continue;
    }
    for (var i = 0; i < wanted.length; i++) {
      final want = wanted[i];
      final got = res.results[i];
      if (got.index != want['index'] || got.status != want['status']) {
        stderr.writeln('FAIL $name[$i]: ${got.toJson()} != $want');
        failures++;
      }
      if (want['reason'] != null && got.reason != want['reason']) {
        stderr.writeln('FAIL $name[$i]: reason ${got.reason} != ${want['reason']}');
        failures++;
      }
      if (want['field'] != null && got.field != want['field']) {
        stderr.writeln('FAIL $name[$i]: field ${got.field} != ${want['field']}');
        failures++;
      }
    }
  }
  if (failures > 0) {
    stderr.writeln('$failures fixture check(s) failed');
    exit(1);
  }
  stdout.writeln('dart fixtures ok: ${fixtures.length} cases, catalog ${manifest['catalog_version']}');
}
