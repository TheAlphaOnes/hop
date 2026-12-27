# How hop is decided

hop is small, and this page is as well. It says who decides today, and what has to happen before that changes.

## Two things

**The program** `hop` is one implementation. Its maintainers decide what goes in, as in most projects.

**[The protocol](spec/README.md)** belongs to all who implement it. It has stricter rules, because others build on it.

## A change of the protocol

1. **Open a [proposal](https://github.com/TheAlphaOnes/hop/issues/new?template=protocol.yml).** What can't be done today, what
   the lines look like, and what an old client and an old gate do when they see them.
2. **It stays open for at least 14 days**, so that others can say what it breaks for them. A fix of a security hole does not wait.
3. **It needs three things to be accepted:** it works in at least one implementation, the text and the schema say it, and the
   kit in `spec/conformance` checks it.
4. **It must work between an old and a new hop**, in both directions.

Try something first with a name that begins with `x-`. Nobody has to agree to that.

These will be refused: a message that gives an agent more rights or approves a command, cryptography of our own, and
anything that needs a server of ours.

## Who decides

Today: the maintainers of [TheAlphaOnes](https://github.com/TheAlphaOnes), in the open, in the issue. No is given
with a reason.

- **To become a maintainer:** a few good changes and reviews, and a maintainer who asks you.
- **When another implementation is in real use**, the people behind it should have a say about the protocol too, and this
  page gets a rule for it. Until then, a rule would be about nobody.

## Your rights

What was released under [Apache-2.0](LICENSE) stays so. There is no agreement to sign: you keep the rights to what you
wrote, and give it under the same licence as the rest.
