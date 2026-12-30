//! Writes the answers for Somnus.

use std::fmt::Write;

/// An object being written.
pub struct Object<'a> {
    out: &'a mut String,
    first: bool,
}

/// The text of one object.
pub fn object(fill: impl FnOnce(&mut Object)) -> String {
    let mut out = String::new();
    Object::write(&mut out, fill);
    out
}

fn quoted(out: &mut String, s: &str) {
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            c if c < ' ' => {
                let _ = write!(out, "\\u{:04x}", c as u32);
            }
            c => out.push(c),
        }
    }
    out.push('"');
}

impl<'a> Object<'a> {
    fn write(out: &'a mut String, fill: impl FnOnce(&mut Object)) {
        out.push('{');
        let mut o = Object { out, first: true };
        fill(&mut o);
        o.out.push('}');
    }

    fn key(&mut self, k: &str) {
        if !self.first {
            self.out.push(',');
        }
        self.first = false;
        let _ = write!(self.out, "\"{k}\":");
    }

    pub fn num(&mut self, k: &str, v: impl std::fmt::Display) {
        self.key(k);
        let _ = write!(self.out, "{v}");
    }

    pub fn flag(&mut self, k: &str, v: bool) {
        self.num(k, v);
    }

    /// Left out when empty, like everything below.
    pub fn text(&mut self, k: &str, v: &str) {
        if !v.is_empty() {
            self.key(k);
            quoted(self.out, v);
        }
    }

    pub fn object(&mut self, k: &str, fill: impl FnOnce(&mut Object)) {
        self.key(k);
        Object::write(self.out, fill);
    }

    pub fn list<T>(&mut self, k: &str, all: &[T], fill: impl Fn(&mut Object, &T)) {
        if all.is_empty() {
            return;
        }
        self.key(k);
        self.out.push('[');
        for (i, x) in all.iter().enumerate() {
            if i > 0 {
                self.out.push(',');
            }
            Object::write(self.out, |o| fill(o, x));
        }
        self.out.push(']');
    }

    pub fn nums(&mut self, k: &str, all: &[i64]) {
        if !all.is_empty() {
            self.key(k);
            let _ = write!(self.out, "{all:?}");
        }
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn what_a_device_calls_itself() {
        let s = super::object(|o| {
            o.text("a", "x\"\\\u{1}机");
            o.text("b", "");
            o.num("c", -2.5);
            o.flag("d", true);
            o.nums("e", &[1, 2]);
            o.list("f", &[1, 2], |o, n| o.num("n", n));
            o.object("g", |_| {});
        });
        assert_eq!(
            s,
            r#"{"a":"x\"\\\u0001机","c":-2.5,"d":true,"e":[1, 2],"f":[{"n":1},{"n":2}],"g":{}}"#
        );
    }
}
