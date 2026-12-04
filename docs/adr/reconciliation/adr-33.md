## Support by owner

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 33 Release export | Nothing. [ADR-33](../0033-release-export.md) is proposed | Everything. Tests must show a filled file that passes the schema, an unresolved `$from` or schema failure writing nothing, a literal `oci://` location or `sha256:` digest that is not a Release output refused unless wrapped in `$literal`, a hosted job refusing a local schema file, a good file verified and a wrong signer, Release or file refused, and a Definition without `exports` giving the same Plan bytes as today. For `push`, tests against an in-process registry must show both artifacts pushed by digest, a failed push printing no reference and leaving the Run artifact, and verify reading pushed references. A hosted Run must sign a real NVKE manifest, push it to a real registry, and be recorded in [external run references](external-run-references.md) |
