# attr — attr_accessor

The checker refuses `attr_reader`, `attr_writer`, `attr_accessor`, and `attr` without `type:`. A field declaration defines the reader, and there are no setters.

## What cameo refuses

Each is refused by name, with the field declaration to use.

cameo refuses:

```ruby
class Person
  attr_accessor :name
end
```

It fails with:

```text
script.cameo:2: attr_accessor is not supported: a field declaration defines its reader, and there are no setters (see https://15b.it/attr)
```

## Why

`attr_reader` reads an instance variable, which cameo does not have (ivar), and a writer changes an object, which no cameo value allows (mut). A field declaration says what the reader would and more: the field's type, which every value is held to, and its place in the object's protobuf message.

## What to write instead

Declare the field with its type: `string :name` defines `name`. `with(name: …)` returns a copy with the field changed.

```ruby
class Person
  string :name
end

ada = Person.new(name: "Ada")
grace = ada.with(name: "Grace")
puts ada.name, grace.name
```

It prints:

```text
Ada
Grace
```

`attr` declares a field too when it is given the type: a class, the name of a class in a string, or `String`, `Integer` or `Float` for a scalar field. `with` takes its changes from a block as well, which gets the instance and returns a map.

```ruby
class Name
  string :value
end
class User
  attr :name, type: Name
  attr :age, type: Integer, default: 0
end
user = User.new(name: Name.new(value: " ada "))
fixed = user.with { |u| { name: u.name.with(value: u.name.value.strip) } }
p user.name.value, fixed.name.value, fixed.age
```

It prints:

```text
" ada "
"ada"
0
```
